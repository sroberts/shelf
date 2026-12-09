package kosync

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNoHighlight is returned when a highlight id matches nothing the account
// owns.
var ErrNoHighlight = errors.New("kosync: no such highlight")

// highlightsSchema holds passages saved in the web reader.
//
// They live here, beside reading positions, because like positions they
// exist nowhere else: the KOReader sync protocol carries no highlights, so
// the e-reader neither sends nor receives them, and the library index is a
// cache that may be deleted. Created if missing rather than under a new
// schema version, as self_registered is, so an older shelf opening this
// store neither refuses it nor needs to know.
//
// A highlight is keyed by the book's SHA-256, not its KOReader document id:
// the reader's copy of a book can have different bytes from the library's
// (optimized or converted on sync), and a highlight belongs to the library
// book. A metadata edit changes the hash, so edits move highlights to the
// new one (MoveHighlights).
const highlightsSchema = `
CREATE TABLE IF NOT EXISTS highlights (
  id          INTEGER PRIMARY KEY,
  username    TEXT NOT NULL,
  book        TEXT NOT NULL,
  -- KOReader-style XPointers bounding the passage, so a highlight is found
  -- again the same way a reading position is.
  start_ptr   TEXT NOT NULL,
  end_ptr     TEXT NOT NULL,
  -- The passage as it read when saved: shown in lists without opening the
  -- book, and a way to re-find it if the pointers stop resolving.
  text        TEXT NOT NULL,
  note        TEXT NOT NULL DEFAULT '',
  color       TEXT NOT NULL DEFAULT '',
  percentage  REAL NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS highlights_user_book ON highlights(username, book);
`

func (s *Store) ensureHighlights() error {
	if _, err := s.db.Exec(highlightsSchema); err != nil {
		return fmt.Errorf("kosync: create highlights: %w", err)
	}
	return nil
}

// Highlight is a saved passage, with an optional note.
type Highlight struct {
	ID         int64   `json:"id"`
	Book       string  `json:"-"`
	Start      string  `json:"start"`
	End        string  `json:"end"`
	Text       string  `json:"text"`
	Note       string  `json:"note,omitempty"`
	Color      string  `json:"color,omitempty"`
	Percentage float64 `json:"percentage"`
	CreatedAt  int64   `json:"created_at"`
	UpdatedAt  int64   `json:"updated_at"`
}

// Limits on what one highlight may hold. A passage is a quotation, not a
// chapter; the caps keep a runaway selection from bloating the store that
// holds everyone's reading positions.
const (
	MaxHighlightText = 4000
	MaxHighlightNote = 4000
	maxPointer       = 1024
)

// HighlightColors are the colors a highlight may take; empty is the default.
var HighlightColors = []string{"", "yellow", "green", "blue", "pink"}

func validColor(c string) bool {
	for _, ok := range HighlightColors {
		if c == ok {
			return true
		}
	}
	return false
}

func (h *Highlight) validate() error {
	h.Text = strings.TrimSpace(h.Text)
	h.Note = strings.TrimSpace(h.Note)
	switch {
	case h.Book == "":
		return fmt.Errorf("kosync: a highlight needs a book")
	case h.Start == "" || h.End == "":
		return fmt.Errorf("kosync: a highlight needs a start and an end")
	case len(h.Start) > maxPointer || len(h.End) > maxPointer:
		return fmt.Errorf("kosync: highlight position too long")
	case h.Text == "":
		return fmt.Errorf("kosync: a highlight needs its text")
	case len(h.Text) > MaxHighlightText:
		return fmt.Errorf("kosync: a highlight can hold at most %d bytes of text", MaxHighlightText)
	case len(h.Note) > MaxHighlightNote:
		return fmt.Errorf("kosync: a note can hold at most %d bytes", MaxHighlightNote)
	case !validColor(h.Color):
		return fmt.Errorf("kosync: unknown highlight color %q", h.Color)
	case h.Percentage < 0 || h.Percentage > 1:
		return fmt.Errorf("kosync: highlight percentage must be between 0 and 1")
	}
	return nil
}

// AddHighlight saves a highlight and fills in its id and timestamps.
func (s *Store) AddHighlight(username string, h *Highlight) error {
	if err := h.validate(); err != nil {
		return err
	}
	now := time.Now().Unix()
	res, err := s.db.Exec(`
INSERT INTO highlights (username, book, start_ptr, end_ptr, text, note, color, percentage, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?)`,
		NormalizeUsername(username), h.Book, h.Start, h.End, h.Text, h.Note, h.Color, h.Percentage, now, now)
	if err != nil {
		return fmt.Errorf("kosync: save highlight: %w", err)
	}
	h.ID, _ = res.LastInsertId()
	h.CreatedAt, h.UpdatedAt = now, now
	return nil
}

// Highlights lists an account's highlights in a book, in reading order.
func (s *Store) Highlights(username, book string) ([]Highlight, error) {
	rows, err := s.db.Query(`
SELECT id, book, start_ptr, end_ptr, text, note, color, percentage, created_at, updated_at
FROM highlights WHERE username = ? AND book = ? ORDER BY percentage, id`,
		NormalizeUsername(username), book)
	if err != nil {
		return nil, fmt.Errorf("kosync: list highlights: %w", err)
	}
	defer rows.Close()
	out := []Highlight{}
	for rows.Next() {
		var h Highlight
		if err := rows.Scan(&h.ID, &h.Book, &h.Start, &h.End, &h.Text, &h.Note, &h.Color, &h.Percentage, &h.CreatedAt, &h.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// HighlightCounts returns how many highlights an account has per book.
func (s *Store) HighlightCounts(username string) (map[string]int, error) {
	rows, err := s.db.Query(`SELECT book, count(*) FROM highlights WHERE username = ? GROUP BY book`, NormalizeUsername(username))
	if err != nil {
		return nil, fmt.Errorf("kosync: count highlights: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var (
			book string
			n    int
		)
		if err := rows.Scan(&book, &n); err != nil {
			return nil, err
		}
		out[book] = n
	}
	return out, rows.Err()
}

// UpdateHighlight changes a highlight's note and color. The passage itself
// is fixed: a different passage is a different highlight.
func (s *Store) UpdateHighlight(username string, id int64, note, color string) (*Highlight, error) {
	note = strings.TrimSpace(note)
	if len(note) > MaxHighlightNote {
		return nil, fmt.Errorf("kosync: a note can hold at most %d bytes", MaxHighlightNote)
	}
	if !validColor(color) {
		return nil, fmt.Errorf("kosync: unknown highlight color %q", color)
	}
	username = NormalizeUsername(username)
	res, err := s.db.Exec(`UPDATE highlights SET note = ?, color = ?, updated_at = ? WHERE id = ? AND username = ?`,
		note, color, time.Now().Unix(), id, username)
	if err != nil {
		return nil, fmt.Errorf("kosync: update highlight: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNoHighlight
	}
	var h Highlight
	err = s.db.QueryRow(`
SELECT id, book, start_ptr, end_ptr, text, note, color, percentage, created_at, updated_at
FROM highlights WHERE id = ?`, id).
		Scan(&h.ID, &h.Book, &h.Start, &h.End, &h.Text, &h.Note, &h.Color, &h.Percentage, &h.CreatedAt, &h.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("kosync: read highlight: %w", err)
	}
	return &h, nil
}

// DeleteHighlight removes one of an account's highlights.
func (s *Store) DeleteHighlight(username string, id int64) error {
	res, err := s.db.Exec(`DELETE FROM highlights WHERE id = ? AND username = ?`, id, NormalizeUsername(username))
	if err != nil {
		return fmt.Errorf("kosync: delete highlight: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoHighlight
	}
	return nil
}

// MoveHighlights re-keys every account's highlights from one book hash to
// another, for a metadata edit that rewrote the file. The passages are
// unchanged by an edit, so their pointers still hold.
func (s *Store) MoveHighlights(from, to string) error {
	if from == "" || to == "" || from == to {
		return nil
	}
	if _, err := s.db.Exec(`UPDATE highlights SET book = ? WHERE book = ?`, to, from); err != nil {
		return fmt.Errorf("kosync: move highlights: %w", err)
	}
	return nil
}

// deleteUserHighlights is part of DeleteUser's transaction.
func deleteUserHighlights(tx *sql.Tx, username string) error {
	if _, err := tx.Exec(`DELETE FROM highlights WHERE username = ?`, username); err != nil {
		return fmt.Errorf("kosync: delete highlights: %w", err)
	}
	return nil
}
