package kosync

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNoDelivery is returned when a delivery id matches nothing the account
// owns. Another account's delivery is reported the same way as one that does
// not exist, so a reader account cannot probe for ids.
var ErrNoDelivery = errors.New("kosync: no such delivery")

// deliveriesSchema holds books queued for a reader account.
//
// A delivery is a book the reader fetches on its own the next time it checks
// in: shelf never reaches the reader, which is asleep nearly all the time, so
// the reader asks for its pending deliveries over the catalog and confirms
// each one it saved. Kept here rather than in the index because the index is
// a cache that may be deleted, and a queue rebuilt from nothing would either
// lose what was waiting or resend what had arrived. Created if missing rather
// than under a new schema version, as highlights are, so an older shelf
// opening this store neither refuses it nor needs to know.
//
// Keyed by the book's SHA-256, as highlights are: that is what the catalog
// serves bytes by, and a metadata edit moves the rows to the new hash
// (MoveDeliveries).
//
// Two timestamps, because they answer different questions. sent_at is the
// last time shelf wrote the whole file to the reader; delivered_at is the
// reader saying it validated and saved it. A book that keeps getting sent and
// never confirmed points at the reader (a full card, a file it will not open),
// not at the network.
const deliveriesSchema = `
CREATE TABLE IF NOT EXISTS deliveries (
  id           INTEGER PRIMARY KEY,
  username     TEXT NOT NULL,
  sha256       TEXT NOT NULL,
  -- The title when it was queued, so the queue reads sensibly even after the
  -- book has left the index.
  title        TEXT NOT NULL,
  -- What queued it: 'manual', or later 'shelf:<name>' and 'brief'.
  source       TEXT NOT NULL,
  enqueued_at  INTEGER NOT NULL,
  sent_at      INTEGER,
  delivered_at INTEGER,
  attempts     INTEGER NOT NULL DEFAULT 0,
  UNIQUE (username, sha256)
);
CREATE INDEX IF NOT EXISTS deliveries_pending ON deliveries(username, delivered_at);
`

func (s *Store) ensureDeliveries() error {
	if _, err := s.db.Exec(deliveriesSchema); err != nil {
		return fmt.Errorf("kosync: create deliveries: %w", err)
	}
	return nil
}

// Delivery is one book queued for a reader account.
type Delivery struct {
	ID          int64
	Username    string
	SHA256      string
	Title       string
	Source      string
	EnqueuedAt  int64
	SentAt      int64 // 0: never sent in full
	DeliveredAt int64 // 0: not yet confirmed by the reader
	Attempts    int
}

// Pending reports whether the reader has yet to confirm it.
func (d *Delivery) Pending() bool { return d.DeliveredAt == 0 }

// DeliverySourceManual is a delivery someone asked for by hand.
const DeliverySourceManual = "manual"

const deliveryColumns = `id, username, sha256, title, source, enqueued_at,
	COALESCE(sent_at, 0), COALESCE(delivered_at, 0), attempts`

func scanDelivery(row interface{ Scan(...any) error }) (*Delivery, error) {
	var d Delivery
	if err := row.Scan(&d.ID, &d.Username, &d.SHA256, &d.Title, &d.Source, &d.EnqueuedAt,
		&d.SentAt, &d.DeliveredAt, &d.Attempts); err != nil {
		return nil, err
	}
	return &d, nil
}

// EnqueueDelivery queues a book for an account and reports whether that
// changed anything.
//
// Queuing a book that is already waiting is a no-op that returns the waiting
// row. Queuing one the reader has already confirmed sends it again: asking
// for it is the clearest sign the copy on the reader is gone or unwanted, and
// a second row would only make the queue harder to read.
func (s *Store) EnqueueDelivery(username, sha256, title, source string) (*Delivery, bool, error) {
	username = NormalizeUsername(username)
	if sha256 == "" {
		return nil, false, errors.New("kosync: delivery needs a book hash")
	}
	if source == "" {
		source = DeliverySourceManual
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT count(*) FROM users WHERE username = ?`, username).Scan(&exists); err != nil {
		return nil, false, fmt.Errorf("kosync: read user: %w", err)
	}
	if exists == 0 {
		return nil, false, ErrNoSuchUser
	}

	existing, err := scanDelivery(tx.QueryRow(
		`SELECT `+deliveryColumns+` FROM deliveries WHERE username = ? AND sha256 = ?`, username, sha256))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		existing = nil
	case err != nil:
		return nil, false, fmt.Errorf("kosync: read delivery: %w", err)
	}

	now := time.Now().Unix()
	switch {
	case existing != nil && existing.Pending():
		return existing, false, nil
	case existing != nil:
		if _, err := tx.Exec(`UPDATE deliveries
			SET title = ?, source = ?, enqueued_at = ?, sent_at = NULL, delivered_at = NULL, attempts = 0
			WHERE id = ?`, title, source, now, existing.ID); err != nil {
			return nil, false, fmt.Errorf("kosync: requeue delivery: %w", err)
		}
	default:
		if _, err := tx.Exec(`INSERT INTO deliveries (username, sha256, title, source, enqueued_at)
			VALUES (?, ?, ?, ?, ?)`, username, sha256, title, source, now); err != nil {
			return nil, false, fmt.Errorf("kosync: queue delivery: %w", err)
		}
	}

	d, err := scanDelivery(tx.QueryRow(
		`SELECT `+deliveryColumns+` FROM deliveries WHERE username = ? AND sha256 = ?`, username, sha256))
	if err != nil {
		return nil, false, fmt.Errorf("kosync: read delivery: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return d, true, nil
}

// DeliverySourceShelf prefixes the source of a delivery an auto-delivering
// shelf queued: "shelf:<name>".
const DeliverySourceShelf = "shelf:"

// DeliverySourceBrief is the source of a morning brief.
const DeliverySourceBrief = "brief"

// EnqueueNewDelivery queues a book for an account unless it was ever queued
// for it, and reports whether it queued it.
//
// This is the automatic form. EnqueueDelivery resends a book the reader
// already confirmed, which is right when someone asks for it again, but an
// auto-delivering shelf runs after every scan: resending would deliver every
// book on it again each time.
func (s *Store) EnqueueNewDelivery(username, sha256, title, source string) (bool, error) {
	username = NormalizeUsername(username)
	if sha256 == "" {
		return false, errors.New("kosync: delivery needs a book hash")
	}
	if source == "" {
		source = DeliverySourceManual
	}

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT count(*) FROM users WHERE username = ?`, username).Scan(&exists); err != nil {
		return false, fmt.Errorf("kosync: read user: %w", err)
	}
	if exists == 0 {
		return false, ErrNoSuchUser
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO deliveries (username, sha256, title, source, enqueued_at)
		VALUES (?, ?, ?, ?, ?)`, username, sha256, title, source, time.Now().Unix())
	if err != nil {
		return false, fmt.Errorf("kosync: queue delivery: %w", err)
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return n > 0, nil
}

// Deliveries lists deliveries, oldest first. An empty username lists every
// account's; pendingOnly leaves out the ones the reader has confirmed.
func (s *Store) Deliveries(username string, pendingOnly bool) ([]Delivery, error) {
	var (
		where []string
		args  []any
	)
	if username != "" {
		where = append(where, "username = ?")
		args = append(args, NormalizeUsername(username))
	}
	if pendingOnly {
		where = append(where, "delivered_at IS NULL")
	}
	q := `SELECT ` + deliveryColumns + ` FROM deliveries`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY enqueued_at, id"

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("kosync: list deliveries: %w", err)
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, fmt.Errorf("kosync: read delivery: %w", err)
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// Delivery returns one of an account's deliveries.
func (s *Store) Delivery(username string, id int64) (*Delivery, error) {
	d, err := scanDelivery(s.db.QueryRow(
		`SELECT `+deliveryColumns+` FROM deliveries WHERE id = ? AND username = ?`, id, NormalizeUsername(username)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoDelivery
	}
	if err != nil {
		return nil, fmt.Errorf("kosync: read delivery: %w", err)
	}
	return d, nil
}

// RecordDeliveryAttempt counts one request for a delivery's file, finished or
// not.
func (s *Store) RecordDeliveryAttempt(username string, id int64) error {
	return s.updateDelivery(`UPDATE deliveries SET attempts = attempts + 1 WHERE id = ? AND username = ?`,
		username, id)
}

// MarkDeliverySent records that the whole file reached the reader's socket.
// It does not take the delivery off the queue; only the reader's ack does.
func (s *Store) MarkDeliverySent(username string, id int64) error {
	return s.updateDelivery(`UPDATE deliveries SET sent_at = ? WHERE id = ? AND username = ?`,
		username, id, time.Now().Unix())
}

// AckDelivery records the reader's confirmation that it saved the book.
// Repeating it is harmless and keeps the first confirmation's time, so a
// reader that lost the answer to its ack can send it again.
func (s *Store) AckDelivery(username string, id int64) error {
	return s.updateDelivery(`UPDATE deliveries SET delivered_at = COALESCE(delivered_at, ?) WHERE id = ? AND username = ?`,
		username, id, time.Now().Unix())
}

// updateDelivery runs an update whose last two placeholders are id and
// username, after any leading args, and maps "no row" to ErrNoDelivery.
func (s *Store) updateDelivery(query, username string, id int64, leading ...any) error {
	args := append(leading, id, NormalizeUsername(username))
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return fmt.Errorf("kosync: update delivery: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoDelivery
	}
	return nil
}

// CancelDelivery removes a delivery, whoever it is for. Removing one the
// reader already confirmed only forgets the record; the reader's copy stays.
func (s *Store) CancelDelivery(id int64) error {
	res, err := s.db.Exec(`DELETE FROM deliveries WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("kosync: cancel delivery: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoDelivery
	}
	return nil
}

// MoveDeliveries re-keys deliveries from one book hash to another, for a
// metadata edit that rewrote the file, so a queued book is still found by the
// hash the catalog now serves it under.
//
// An account that somehow has both hashes queued keeps the row already at the
// new hash; the old one is dropped rather than left pointing at bytes that no
// longer exist.
func (s *Store) MoveDeliveries(from, to string) error {
	if from == "" || to == "" || from == to {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE OR IGNORE deliveries SET sha256 = ? WHERE sha256 = ?`, to, from); err != nil {
		return fmt.Errorf("kosync: move deliveries: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM deliveries WHERE sha256 = ?`, from); err != nil {
		return fmt.Errorf("kosync: move deliveries: %w", err)
	}
	return tx.Commit()
}

// deleteUserDeliveries is part of DeleteUser's transaction.
func deleteUserDeliveries(tx *sql.Tx, username string) error {
	if _, err := tx.Exec(`DELETE FROM deliveries WHERE username = ?`, username); err != nil {
		return fmt.Errorf("kosync: delete deliveries: %w", err)
	}
	return nil
}
