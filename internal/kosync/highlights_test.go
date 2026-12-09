package kosync

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func highlight(book, text string, pct float64) *Highlight {
	return &Highlight{Book: book, Start: "/body/DocFragment[2]/body/p[3]/text().0", End: "/body/DocFragment[2]/body/p[3]/text().12", Text: text, Percentage: pct}
}

func TestHighlightsAreAnAccountsOwnInReadingOrder(t *testing.T) {
	s := newStore(t)
	for _, h := range []*Highlight{highlight("b1", "later", 0.8), highlight("b1", "earlier", 0.2), highlight("b2", "other book", 0.5)} {
		if err := s.AddHighlight("reader", h); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddHighlight("someone", highlight("b1", "not mine", 0.1)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Highlights("reader", "b1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Text != "earlier" || got[1].Text != "later" {
		t.Errorf("highlights = %+v, want earlier then later", got)
	}
	counts, _ := s.HighlightCounts("reader")
	if counts["b1"] != 2 || counts["b2"] != 1 {
		t.Errorf("counts = %v", counts)
	}
}

func TestHighlightValidation(t *testing.T) {
	s := newStore(t)
	for name, h := range map[string]*Highlight{
		"no text":     highlight("b", "   ", 0.1),
		"no book":     highlight("", "x", 0.1),
		"bad color":   {Book: "b", Start: "a", End: "b", Text: "x", Color: "javascript:"},
		"too long":    highlight("b", strings.Repeat("x", MaxHighlightText+1), 0.1),
		"bad percent": highlight("b", "x", 1.5),
	} {
		if err := s.AddHighlight("reader", h); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
}

func TestUpdateAndDeleteOnlyTouchTheOwnersHighlight(t *testing.T) {
	s := newStore(t)
	h := highlight("b", "passage", 0.3)
	if err := s.AddHighlight("reader", h); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateHighlight("someone", h.ID, "mine now", ""); !errors.Is(err, ErrNoHighlight) {
		t.Errorf("another account's update: %v, want ErrNoHighlight", err)
	}
	if err := s.DeleteHighlight("someone", h.ID); !errors.Is(err, ErrNoHighlight) {
		t.Errorf("another account's delete: %v, want ErrNoHighlight", err)
	}
	got, err := s.UpdateHighlight("reader", h.ID, " a note ", "green")
	if err != nil || got.Note != "a note" || got.Color != "green" || got.Text != "passage" {
		t.Fatalf("update = %+v, %v", got, err)
	}
	if err := s.DeleteHighlight("reader", h.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.Highlights("reader", "b"); len(left) != 0 {
		t.Errorf("after delete: %d highlights", len(left))
	}
}

func TestMoveHighlightsFollowsAnEdit(t *testing.T) {
	s := newStore(t)
	s.AddHighlight("reader", highlight("old", "kept", 0.4))
	if err := s.MoveHighlights("old", "new"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Highlights("reader", "new"); len(got) != 1 {
		t.Errorf("after move: %d highlights under the new hash, want 1", len(got))
	}
}

func TestDeleteUserTakesHighlightsWithIt(t *testing.T) {
	s := newStore(t)
	if err := s.CreateUser("reader", PasswordKey("pw")); err != nil {
		t.Fatal(err)
	}
	s.AddHighlight("reader", highlight("b", "gone", 0.4))
	if err := s.DeleteUser("reader"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateUser("reader", PasswordKey("pw2")); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Highlights("reader", "b"); len(got) != 0 {
		t.Errorf("a new account of the same name inherited %d highlights", len(got))
	}
}

// A store made by an older shelf has no highlights table; opening it adds
// one without a schema version change.
func TestOlderStoreGainsHighlights(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kosync.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE highlights`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.AddHighlight("reader", highlight("b", "works", 0.1)); err != nil {
		t.Errorf("after reopening: %v", err)
	}
}
