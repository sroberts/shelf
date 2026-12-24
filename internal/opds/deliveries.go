package opds

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

// Deliveries are books queued for one reader account, which the reader
// fetches the next time it checks in.
//
// Shelf never reaches the reader: the reader asks GET /opds/deliveries for
// what is waiting, downloads each entry from its acquisition link, and then
// POSTs /opds/deliveries/{id}/ack for each book it validated and saved. An
// entry stays in the feed until it is acknowledged, so a download cut off
// halfway, or one the reader could not save, simply comes back next time.
// The id the ack needs is the tail of the entry's <id>, urn:shelf:delivery:N,
// which the firmware's parser keeps.

const (
	deliveriesPath   = "/opds/deliveries"
	deliveryPrefix   = deliveriesPath + "/"
	deliveryIDPrefix = "urn:shelf:delivery:"
)

// DeliveryStore is the per-account delivery queue; *kosync.Store satisfies
// it. Every method is scoped to an account, and one account's id is
// ErrNoDelivery to another.
type DeliveryStore interface {
	Deliveries(username string, pendingOnly bool) ([]kosync.Delivery, error)
	Delivery(username string, id int64) (*kosync.Delivery, error)
	RecordDeliveryAttempt(username string, id int64) error
	MarkDeliverySent(username string, id int64) error
	AckDelivery(username string, id int64) error
}

// account requires a signed-in account, even when the rest of the catalog is
// open: a delivery belongs to someone, and the queue says what they read.
func (s *Server) account(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		check := s.Auth
		if check == nil {
			check = s.Accounts
		}
		if s.Deliveries == nil || check == nil {
			http.Error(w, "deliveries are not available on this server", http.StatusNotFound)
			return
		}
		user, ok := s.signIn(w, r, check)
		if !ok {
			return
		}
		next(w, r, kosync.NormalizeUsername(user))
	}
}

func (s *Server) handleDeliveries(w http.ResponseWriter, r *http.Request, user string) {
	pending, err := s.Deliveries.Deliveries(user, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f, err := s.catalog.Deliveries(pending)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The queue changes as the reader works through it; a cached copy would
	// offer books that were already acknowledged.
	w.Header().Set("Cache-Control", "no-store")
	s.writeFeed(w, r, f)
}

func (s *Server) handleDeliveryFile(w http.ResponseWriter, r *http.Request, user string) {
	// The name is the delivery id plus ".epub", the extension being for the
	// firmware's preference for an href containing it.
	name := r.PathValue("name")
	if i := strings.IndexByte(name, '.'); i >= 0 {
		name = name[:i]
	}
	d, ok := s.delivery(w, r, user, name)
	if !ok {
		return
	}
	if err := s.Deliveries.RecordDeliveryAttempt(user, d.ID); err != nil {
		s.log.Warn("opds: could not count delivery attempt", "id", d.ID, "err", err)
	}

	book, err := s.lookup(d.SHA256)
	if err != nil {
		if errors.Is(err, errNotFound) {
			s.log.Warn("opds: delivered book is no longer in the library", "id", d.ID, "title", d.Title)
		}
		s.fail(w, r, err)
		return
	}
	if !s.serveBook(w, r, book) {
		return
	}
	if err := s.Deliveries.MarkDeliverySent(user, d.ID); err != nil {
		s.log.Warn("opds: could not record delivery sent", "id", d.ID, "err", err)
		return
	}
	s.log.Info("delivery sent", "id", d.ID, "username", user, "title", d.Title)
}

func (s *Server) handleDeliveryAck(w http.ResponseWriter, r *http.Request, user string) {
	d, ok := s.delivery(w, r, user, r.PathValue("id"))
	if !ok {
		return
	}
	if err := s.Deliveries.AckDelivery(user, d.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.log.Info("delivery confirmed", "id", d.ID, "username", user, "title", d.Title)
	w.WriteHeader(http.StatusNoContent)
}

// delivery resolves an id from the path to one of the caller's deliveries.
// Unparseable, unknown and someone else's are all the same 404.
func (s *Server) delivery(w http.ResponseWriter, r *http.Request, user, raw string) (*kosync.Delivery, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		s.fail(w, r, errNotFound)
		return nil, false
	}
	d, err := s.Deliveries.Delivery(user, id)
	if errors.Is(err, kosync.ErrNoDelivery) {
		s.fail(w, r, errNotFound)
		return nil, false
	}
	if err != nil {
		s.fail(w, r, err)
		return nil, false
	}
	return d, true
}

// Deliveries builds the feed of an account's pending deliveries, oldest
// first, at most one page of them: the rest wait for the next check-in
// rather than for a next-page link the reader would have to follow.
//
// A delivery whose book has left the index, or is not an EPUB the firmware
// can download, is left out. It stays queued, and the queue shows it.
func (c *Catalog) Deliveries(pending []kosync.Delivery) (*Feed, error) {
	f := newFeed("urn:shelf:deliveries", "Deliveries", c.now(), deliveriesPath)
	for _, d := range pending {
		if len(f.Entries) == c.pageSize() {
			break
		}
		matches, err := c.db.BySHA256(d.SHA256)
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 || matches[0].Format != library.FormatEPUB {
			continue
		}
		f.Entries = append(f.Entries, c.deliveryEntry(d, matches[0]))
	}
	return f, nil
}

// SourceScheme is the category scheme that names why a delivery was queued.
// The firmware reads one term from it, SourceBrief, and files a morning brief
// apart from other books so it can open the newest and prune the rest.
const (
	SourceScheme = "urn:shelf:source"
	SourceBrief  = "brief"
)

// deliveryEntry is a book entry whose id and acquisition link name the
// delivery rather than the book, so the download and the ack are counted
// against the right row.
func (c *Catalog) deliveryEntry(d kosync.Delivery, b *library.Book) Entry {
	e := c.bookEntry(b)
	e.ID = deliveryIDPrefix + strconv.FormatInt(d.ID, 10)
	for i := range e.Links {
		if e.Links[i].Rel == RelAcquisition {
			e.Links[i].Href = DeliveryHref(d.ID)
		}
	}
	if d.Source == kosync.DeliverySourceBrief {
		e.Categories = append(e.Categories, Category{Scheme: SourceScheme, Term: SourceBrief})
	}
	return e
}

// DeliveryHref is where a delivery's file is fetched.
func DeliveryHref(id int64) string {
	return deliveryPrefix + strconv.FormatInt(id, 10) + extFor(library.FormatEPUB)
}

// countingWriter records what a handler wrote, so a download can be called
// complete only when every byte went out.
type countingWriter struct {
	http.ResponseWriter
	code int
	n    int64
	err  error
}

func (w *countingWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *countingWriter) Write(p []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.n += int64(n)
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

func (w *countingWriter) status() int {
	if w.code == 0 {
		return http.StatusOK
	}
	return w.code
}

// Unwrap lets http.ResponseController reach the connection underneath.
func (w *countingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
