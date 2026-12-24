package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
	"github.com/sroberts/shelf/internal/opds"
	"github.com/sroberts/shelf/internal/syncrun"
)

// DeliveryStore is the per-account delivery queue; *kosync.Store satisfies
// it. The reader's own side of the queue (the feed, the download and the
// ack) is served by the catalog; this is the side an admin drives.
type DeliveryStore interface {
	EnqueueDelivery(username, sha256, title, source string) (*kosync.Delivery, bool, error)
	// EnqueueNewDelivery queues a book only if it was never queued for the
	// account: the form an auto-delivering shelf uses.
	EnqueueNewDelivery(username, sha256, title, source string) (bool, error)
	Deliveries(username string, pendingOnly bool) ([]kosync.Delivery, error)
	CancelDelivery(id int64) error
	// MoveDeliveries follows a metadata edit to the book's new hash.
	MoveDeliveries(from, to string) error
	UserList() ([]kosync.UserInfo, error)
}

// Delivery statuses, in the order a delivery moves through them.
const (
	// DeliveryPending: queued, and the reader has not fetched all of it.
	DeliveryPending = "pending"
	// DeliverySent: shelf wrote the whole file, and the reader has not yet
	// said it saved it. One that stays here points at the reader.
	DeliverySent = "sent"
	// DeliveryDelivered: the reader confirmed it saved the book.
	DeliveryDelivered = "delivered"
)

// Delivery is a book queued for a reader account, as clients see it.
type Delivery struct {
	ID      int64  `json:"id"`
	Account string `json:"account"`
	// BookID is the book's index id, or 0 when the book has left the index
	// since it was queued.
	BookID      int64  `json:"book_id,omitempty"`
	SHA256      string `json:"sha256"`
	Title       string `json:"title"`
	Source      string `json:"source"`
	Status      string `json:"status"`
	EnqueuedAt  int64  `json:"enqueued_unix"`
	SentAt      int64  `json:"sent_unix,omitempty"`
	DeliveredAt int64  `json:"delivered_unix,omitempty"`
	Attempts    int    `json:"attempts"`
	// Href is where the reader fetches it, relative to the server.
	Href string `json:"href"`
}

// DeliveryResult is what queuing a book returns.
type DeliveryResult struct {
	Delivery Delivery `json:"delivery"`
	// Queued is false when the book was already waiting for that account.
	Queued bool `json:"queued"`
}

func (s *Service) deliveries() (DeliveryStore, error) {
	if s.Deliveries == nil {
		return nil, fmt.Errorf("%w: deliveries are not available", ErrUnavailable)
	}
	return s.Deliveries, nil
}

// Deliver queues a book for a reader account, which fetches it the next
// time it checks in. With no account named, it goes to [kosync] user, or to
// the only account there is.
func (s *Service) Deliver(account string, bookID int64) (*DeliveryResult, error) {
	store, err := s.deliveries()
	if err != nil {
		return nil, err
	}
	who, err := s.deliveryAccount(store, account)
	if err != nil {
		return nil, err
	}
	b, err := s.bookByID(bookID)
	if err != nil {
		return nil, err
	}
	return s.deliverBook(store, who, b)
}

// DeliverBook is Deliver for a book already resolved, as the CLI has it.
func (s *Service) DeliverBook(account string, b *library.Book) (*DeliveryResult, error) {
	store, err := s.deliveries()
	if err != nil {
		return nil, err
	}
	who, err := s.deliveryAccount(store, account)
	if err != nil {
		return nil, err
	}
	return s.deliverBook(store, who, b)
}

func (s *Service) deliverBook(store DeliveryStore, who string, b *library.Book) (*DeliveryResult, error) {
	// The reader downloads only EPUB over the catalog (see opds/compat.go):
	// queuing anything else would leave it waiting forever, unseen.
	if b.Format != library.FormatEPUB {
		return nil, badRequest("only EPUB books can be delivered: the reader downloads nothing else over the catalog, "+
			"and %q is %s", b.DisplayTitle(), strings.ToUpper(string(b.Format)))
	}
	d, queued, err := store.EnqueueDelivery(who, b.SHA256, b.DisplayTitle(), kosync.DeliverySourceManual)
	if errors.Is(err, kosync.ErrNoSuchUser) {
		return nil, fmt.Errorf("%w: no account called %q", ErrNotFound, who)
	}
	if err != nil {
		return nil, err
	}
	return &DeliveryResult{Delivery: s.deliveryView(d), Queued: queued}, nil
}

// AutoDeliver queues every book on a shelf that has deliver_to set for that
// account, unless it was ever queued for it, and returns how many it queued.
//
// It is idempotent, and cheap enough to run after every scan and import: a
// book is queued once, and a delivery the reader confirmed is never resent,
// so deleting a delivered book on the reader keeps it deleted. A book sync
// already put on that account's reader is left alone, so the reader does not
// end up with two copies. Only EPUB is queued (see deliverBook).
//
// A shelf pointing at an account that no longer exists is skipped, and the
// others still run; the error names every shelf that could not.
func (s *Service) AutoDeliver() (int, error) {
	store := s.Deliveries
	if store == nil {
		return 0, nil // deliveries are off; nothing to queue into
	}
	shelves, err := s.DB.ListShelves()
	if err != nil {
		return 0, err
	}

	queued := 0
	var problems []error
	synced := map[string]map[string]bool{}
	for _, sh := range shelves {
		if sh.DeliverTo == "" {
			continue
		}
		who := kosync.NormalizeUsername(sh.DeliverTo)
		books, err := s.DB.ShelfBooks(sh.Name)
		if err != nil {
			problems = append(problems, fmt.Errorf("shelf %q: %w", sh.Name, err))
			continue
		}
		onReader, seen := synced[who]
		if !seen {
			onReader = s.syncedTo(who)
			synced[who] = onReader
		}
		source := kosync.DeliverySourceShelf + sh.Name
		for _, b := range books {
			if b.Format != library.FormatEPUB || onReader[b.Path] {
				continue
			}
			ok, err := store.EnqueueNewDelivery(who, b.SHA256, b.DisplayTitle(), source)
			if errors.Is(err, kosync.ErrNoSuchUser) {
				problems = append(problems, fmt.Errorf("shelf %q delivers to %q, which is not a reader account", sh.Name, who))
				break
			}
			if err != nil {
				problems = append(problems, fmt.Errorf("shelf %q: %w", sh.Name, err))
				break
			}
			if ok {
				queued++
			}
		}
	}
	return queued, errors.Join(problems...)
}

// syncedTo is SyncedTo, or with none set, what the configured devices'
// manifests say.
func (s *Service) syncedTo(account string) map[string]bool {
	switch {
	case s.SyncedTo != nil:
		return s.SyncedTo(account)
	case s.Sync != nil:
		return syncrun.SyncedTo(s.Sync.config(), account)
	}
	return nil
}

// ListDeliveries lists deliveries, oldest first, for one account or all of
// them. status is "", "all", or one of the statuses; "pending" means not yet
// confirmed, so it includes the ones that were sent.
func (s *Service) ListDeliveries(account, status string) ([]Delivery, error) {
	store, err := s.deliveries()
	if err != nil {
		return nil, err
	}
	switch status {
	case "", "all", DeliveryPending, DeliverySent, DeliveryDelivered:
	default:
		return nil, badRequest("status must be all, pending, sent or delivered")
	}
	rows, err := store.Deliveries(kosync.NormalizeUsername(account), status == DeliveryPending || status == DeliverySent)
	if err != nil {
		return nil, err
	}
	out := make([]Delivery, 0, len(rows))
	for i := range rows {
		v := s.deliveryView(&rows[i])
		switch {
		case status == DeliverySent && v.Status != DeliverySent,
			status == DeliveryDelivered && v.Status != DeliveryDelivered:
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// CancelDelivery takes a delivery off the queue. One already delivered only
// loses its record; the reader's copy is not touched.
func (s *Service) CancelDelivery(id int64) error {
	store, err := s.deliveries()
	if err != nil {
		return err
	}
	if errors.Is(store.CancelDelivery(id), kosync.ErrNoDelivery) {
		return fmt.Errorf("%w: no delivery with id %d", ErrNotFound, id)
	}
	return nil
}

// DeliveryAccount is the account a delivery goes to when account is the one
// asked for: it, else [kosync] user, else the only account.
func (s *Service) DeliveryAccount(account string) (string, error) {
	store, err := s.deliveries()
	if err != nil {
		return "", err
	}
	return s.deliveryAccount(store, account)
}

// deliveryAccount is the account a delivery goes to: the one named, else
// [kosync] user, else the only account. Several accounts and no default is
// a question for the caller, not a guess: the wrong account means a book on
// the wrong reader.
func (s *Service) deliveryAccount(store DeliveryStore, account string) (string, error) {
	if who := kosync.NormalizeUsername(account); who != "" {
		return who, nil
	}
	if s.DefaultUser != "" {
		return s.DefaultUser, nil
	}
	users, err := store.UserList()
	if err != nil {
		return "", err
	}
	switch len(users) {
	case 0:
		return "", badRequest("there are no reader accounts; create one for the reader first")
	case 1:
		return users[0].Username, nil
	}
	names := make([]string, 0, len(users))
	for _, u := range users {
		names = append(names, u.Username)
	}
	return "", badRequest("several accounts; name one of: %s", strings.Join(names, ", "))
}

func (s *Service) deliveryView(d *kosync.Delivery) Delivery {
	v := Delivery{
		ID: d.ID, Account: d.Username, SHA256: d.SHA256, Title: d.Title, Source: d.Source,
		EnqueuedAt: d.EnqueuedAt, SentAt: d.SentAt, DeliveredAt: d.DeliveredAt, Attempts: d.Attempts,
		Href: opds.DeliveryHref(d.ID),
	}
	switch {
	case d.DeliveredAt != 0:
		v.Status = DeliveryDelivered
	case d.SentAt != 0:
		v.Status = DeliverySent
	default:
		v.Status = DeliveryPending
	}
	if s.DB != nil {
		if books, err := s.DB.BySHA256(d.SHA256); err == nil && len(books) > 0 {
			v.BookID = books[0].ID
		}
	}
	return v
}

func (s *Server) listDeliveries(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	res, err := s.svc.ListDeliveries(q.Get("account"), q.Get("status"))
	s.respond(w, r, map[string]any{"deliveries": res}, err)
}

func (s *Server) createDelivery(w http.ResponseWriter, r *http.Request, _ string) {
	var body struct {
		Account string `json:"account"`
		BookID  int64  `json:"book_id"`
	}
	if !s.decodeBody(w, r, &body, `body must be {"book_id": N} or {"book_id": N, "account": "..."}`) {
		return
	}
	if body.BookID <= 0 {
		s.fail(w, r, badRequest("book_id is required"))
		return
	}
	res, err := s.svc.Deliver(body.Account, body.BookID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusCreated
	if !res.Queued {
		status = http.StatusOK
	}
	writeJSON(w, status, res)
}

func (s *Server) cancelDelivery(w http.ResponseWriter, r *http.Request, _ string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.fail(w, r, fmt.Errorf("%w: no delivery with id %q", ErrNotFound, r.PathValue("id")))
		return
	}
	if err := s.svc.CancelDelivery(id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
