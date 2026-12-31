package brief

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/shelf/internal/epub"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

type fixture struct {
	db    *library.DB
	root  string
	store *kosync.Store
	b     *Builder
}

// newFixture is a library holding two mail issues, one with an import-time
// summary and one without, plus a book that did not come by mail.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "library")

	write := func(rel string, b epub.SimpleBook) {
		var buf bytes.Buffer
		if err := epub.WriteSimple(&buf, b); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	write("Mail/Stratechery/a.epub", epub.SimpleBook{
		Identifier: "urn:shelf:mail:1@example.com", Title: "2026-12-20 Aggregation, again",
		Authors: []string{"Ben"}, Series: "Stratechery", Date: day,
		Description: "Why bundles win.",
		Paragraphs:  []string{"Long body that the summary stands in for."},
	})
	write("Mail/Sender/b.epub", epub.SimpleBook{
		Identifier: "urn:shelf:mail:2@example.com", Title: "2026-12-20 Weekly notes",
		Authors: []string{"Sender"}, Series: "Mail", Date: day,
		Paragraphs: []string{"First paragraph of the notes.", "Second paragraph."},
	})
	write("Le Guin/Earthsea.epub", epub.SimpleBook{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}})

	db, err := library.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Scan(context.Background(), root, library.ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	store, err := kosync.OpenStore(filepath.Join(dir, "progress.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.CreateUser("x4", kosync.PasswordKey("pw")); err != nil {
		t.Fatal(err)
	}

	loc := time.FixedZone("test", -5*3600)
	return &fixture{db: db, root: root, store: store, b: &Builder{
		DB: db, LibraryRoot: root, StageDir: filepath.Join(dir, "stage"),
		Location: loc, Deliveries: store, Account: "x4",
	}}
}

func TestBuildGathersTheDaysMailAndQueuesIt(t *testing.T) {
	f := newFixture(t)
	var prompt string
	f.b.Chat = func(_ context.Context, _, user string, _ int) (string, error) {
		prompt = user
		return "Bundles won.\n\nThe notes were short.", nil
	}

	res, err := f.b.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Items != 2 || res.Book == nil || res.Existed || !res.Queued {
		t.Fatalf("result = %+v", res)
	}
	day := time.Now().In(f.b.Location).Format("2006-01-02")
	if res.Day != day || res.Book.Title != "Morning Brief "+day || res.Book.Series != Series ||
		res.Book.Identifiers["shelf"] != "brief:"+day {
		t.Errorf("book = %+v", res.Book)
	}
	if rel, _ := filepath.Rel(f.root, res.Book.Path); !strings.HasPrefix(rel, "Briefs"+string(filepath.Separator)) {
		t.Errorf("brief landed at %s, want under Briefs/", rel)
	}
	if !strings.Contains(prompt, "Why bundles win.") || !strings.Contains(prompt, "First paragraph of the notes.") ||
		strings.Contains(prompt, "Earthsea") {
		t.Errorf("overview prompt:\n%s", prompt)
	}

	text := bookText(t, res.Book.Path)
	for _, want := range []string{
		"Bundles won.", "The notes were short.",
		"2026-12-20 Aggregation, again", "Stratechery, Ben. Full issue in your library", "Why bundles win.",
		"2026-12-20 Weekly notes", "First paragraph of the notes.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("brief lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Long body") || strings.Contains(text, "Earthsea") {
		t.Errorf("brief carries what it should not:\n%s", text)
	}

	queued, _ := f.store.Deliveries("x4", true)
	if len(queued) != 1 || queued[0].SHA256 != res.Book.SHA256 || queued[0].Source != kosync.DeliverySourceBrief {
		t.Errorf("queue = %+v", queued)
	}

	// Again the same day: nothing new, nothing queued twice.
	again, err := f.b.Build(context.Background())
	if err != nil || !again.Existed || again.Queued || again.Book.Path != res.Book.Path {
		t.Errorf("second build: %+v, %v", again, err)
	}
	if all, _ := f.store.Deliveries("x4", false); len(all) != 1 {
		t.Errorf("deliveries after a second build = %d", len(all))
	}
}

func TestBuildWithoutAnLLMOrWhenItFails(t *testing.T) {
	for name, chat := range map[string]Chat{
		"no llm": nil,
		"llm fails": func(context.Context, string, string, int) (string, error) {
			return "", errors.New("model offline")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.b.Chat = chat
			res, err := f.b.Build(context.Background())
			if err != nil || res.Book == nil {
				t.Fatalf("%+v, %v", res, err)
			}
			if text := bookText(t, res.Book.Path); !strings.Contains(text, "2 issues from your mail since") {
				t.Errorf("no plain opening:\n%s", text)
			}
		})
	}
}

func TestBuildWithNoMailBuildsNothing(t *testing.T) {
	f := newFixture(t)
	// Two days on, everything is outside the lookback.
	f.b.Now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	res, err := f.b.Build(context.Background())
	if err != nil || res.Book != nil || res.Items != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	if all, _ := f.store.Deliveries("", false); len(all) != 0 {
		t.Errorf("queued %+v", all)
	}
	if _, err := os.Stat(filepath.Join(f.root, "Briefs")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an empty brief was written: %v", err)
	}
}

func TestBuildWithoutDeliveriesOnlyBuilds(t *testing.T) {
	f := newFixture(t)
	f.b.Deliveries = nil
	res, err := f.b.Build(context.Background())
	if err != nil || res.Book == nil || res.Queued {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestBuildReportsAMissingAccount(t *testing.T) {
	f := newFixture(t)
	f.b.Account = "kobo"
	res, err := f.b.Build(context.Background())
	if !errors.Is(err, kosync.ErrNoSuchUser) || res == nil || res.Book == nil {
		t.Errorf("%+v, %v; want the brief built and the account named", res, err)
	}
}

// bookText is a built book's text, one block per line.
func bookText(t *testing.T, path string) string {
	t.Helper()
	f, err := epub.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	blocks, err := f.Blocks(0)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, b := range blocks {
		lines = append(lines, b.Text)
	}
	return strings.Join(lines, "\n")
}

func TestNextRunAndCatchUp(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, ny)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	for _, tc := range []struct{ now, want string }{
		{"2026-12-21 05:00", "2026-12-21 05:30"},
		{"2026-12-21 05:30", "2026-12-22 05:30"}, // exactly on time: that one has run
		{"2026-12-21 23:00", "2026-12-22 05:30"},
		// The night clocks go forward, the brief stays at 05:30 wall time.
		{"2026-03-07 06:00", "2026-03-08 05:30"},
	} {
		if got := NextRun(at(tc.now), 5, 30, ny); !got.Equal(at(tc.want)) {
			t.Errorf("NextRun(%s) = %s, want %s", tc.now, got, tc.want)
		}
	}

	for now, want := range map[string]bool{
		"2026-12-21 05:00": false, // not yet: the timer will get it
		"2026-12-21 05:30": true,
		"2026-12-21 09:00": true,
		"2026-12-21 09:31": false, // too late in the day to call it a morning brief
	} {
		if got := DueAtStart(at(now), 5, 30, ny); got != want {
			t.Errorf("DueAtStart(%s) = %v, want %v", now, got, want)
		}
	}
}

func TestScheduleFollowsItsSettings(t *testing.T) {
	loc := time.UTC
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, loc) }
	type step struct {
		now    time.Time
		hour   int
		on     bool
		want   bool
		reason string
	}
	for name, steps := range map[string][]step{
		"started late": {
			{at(1, 6, 10), 5, true, true, "catches up at start"},
			{at(1, 6, 11), 5, true, false, "once"},
			{at(2, 4, 59), 5, true, false, "not yet"},
			{at(2, 5, 0), 5, true, true, "the next day"},
			{at(2, 5, 1), 5, true, false, "once a day"},
		},
		"started too late": {{at(1, 20, 0), 5, true, false, "past the catch-up"}},
		"turned on while running": {
			{at(1, 6, 0), 5, false, false, "off"},
			{at(1, 6, 1), 5, true, false, "already past today"},
			{at(2, 5, 0), 5, true, true, "tomorrow"},
		},
		"moved": {
			{at(1, 4, 0), 5, true, false, "not yet"},
			{at(1, 4, 1), 7, true, false, "moved later"},
			{at(1, 5, 0), 7, true, false, "the old time"},
			{at(1, 7, 0), 7, true, true, "the new time"},
			{at(1, 7, 1), 7, false, false, "off"},
			{at(2, 7, 0), 7, false, false, "still off"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var s Schedule
			for _, st := range steps {
				if got := s.Due(st.now, st.hour, 0, loc, st.on); got != st.want {
					t.Errorf("%s: due = %v at %s", st.reason, got, st.now.Format("2 15:04"))
				}
			}
		})
	}
}
