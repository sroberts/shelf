package kosync

import (
	"errors"
	"testing"
)

func TestAliasesLookupPrefersTheMostRecentPosition(t *testing.T) {
	a := Aliases{}
	a.Add("/lib/a.epub", "sent")
	a.Add("/lib/a.epub", "sent") // recorded by two devices with one profile
	a.Add("/lib/a.epub", "")

	if got := a.IDs("own", "/lib/a.epub"); len(got) != 2 || got[0] != "own" || got[1] != "sent" {
		t.Fatalf("IDs = %v, want [own sent]", got)
	}

	byDoc := map[string]Progress{
		"own":  {Document: "own", Percentage: 0.1, Timestamp: 100},
		"sent": {Document: "sent", Percentage: 0.6, Timestamp: 200},
	}
	p, ok := Positions{ByDoc: byDoc, Aliases: a}.For("own", "/lib/a.epub")
	if !ok || p.Document != "sent" {
		t.Errorf("For = %+v, %v; want the newer position under the sent id", p, ok)
	}

	// The zero value, and a book with no id at all, find nothing.
	if _, ok := (Positions{}).For("own", "/lib/a.epub"); ok {
		t.Error("the zero Positions found progress")
	}
	if _, ok := (Positions{ByDoc: byDoc}).For("", "/lib/other.epub"); ok {
		t.Error("a book with no id found progress")
	}
}

type deleter map[string]bool

func (d deleter) DeleteProgress(_, doc string) error {
	if !d[doc] {
		return ErrNoProgress
	}
	delete(d, doc)
	return nil
}

func TestDeleteProgressAllClearsEveryID(t *testing.T) {
	d := deleter{"sent": true}
	if err := DeleteProgressAll(d, "u", []string{"own", "sent"}); err != nil {
		t.Fatalf("err = %v, want success when any id had a position", err)
	}
	if len(d) != 0 {
		t.Errorf("left %v", d)
	}
	if err := DeleteProgressAll(d, "u", []string{"own", "sent"}); !errors.Is(err, ErrNoProgress) {
		t.Errorf("err = %v, want ErrNoProgress", err)
	}
}
