package syncrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sroberts/shelf/internal/config"
	"github.com/sroberts/shelf/internal/epub"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
	syncpkg "github.com/sroberts/shelf/internal/sync"
)

// fixture is a library of two books and a mounted "card" to sync them to.
// The SD transport needs no hardware, so this runs the real pipeline end to
// end: open, list, prepare, plan, execute, save the manifest.
func fixture(t *testing.T) (*config.Config, config.Device, []*library.Book, string) {
	t.Helper()
	dir := t.TempDir()
	libRoot := filepath.Join(dir, "library")
	card := filepath.Join(dir, "card")
	for _, d := range []string{libRoot, card} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, title := range []string{"First Light", "Second Wind"} {
		f, err := os.Create(filepath.Join(libRoot, title+".epub"))
		if err != nil {
			t.Fatal(err)
		}
		err = epub.WriteSimple(f, epub.SimpleBook{
			Title: title, Authors: []string{"Test Author"},
			Date:       time.Date(2020+i, 1, 1, 0, 0, 0, 0, time.UTC),
			Paragraphs: []string{"Text."},
		})
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	cfg.Paths = config.StoragePaths(filepath.Join(dir, "storage"))
	cfg.LibraryRoot = libRoot
	cfg.NamingTemplate = "{author}/{title}"
	cfg.Sync.InterOpDelay = config.Duration{}
	if err := cfg.Paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	db, err := library.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Scan(context.Background(), libRoot, library.ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	books, err := db.All()
	if err != nil || len(books) != 2 {
		t.Fatalf("books = %d, %v", len(books), err)
	}

	dev := config.Device{Nickname: "card", Root: "/Books", Transport: config.TransportSD, Mount: card}
	return &cfg, dev, books, card
}

func TestPrepareThenExecuteSendsTheBooksOnce(t *testing.T) {
	cfg, dev, books, card := fixture(t)
	ctx := context.Background()

	s, err := Prepare(ctx, cfg, dev, books, Options{})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if _, uploads, _, _ := s.Plan.Counts(); uploads != 2 {
		t.Fatalf("uploads = %d, want 2; ops %v", uploads, s.Plan.Ops)
	}

	var events int
	res, err := s.Execute(ctx, func(syncpkg.Event) { events++ })
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.Completed == 0 || res.Failed != 0 || events == 0 {
		t.Errorf("result %+v, %d events", res, events)
	}
	for _, title := range []string{"First Light", "Second Wind"} {
		if _, err := os.Stat(filepath.Join(card, "Books", "Test Author", title+".epub")); err != nil {
			t.Errorf("%s not on the card: %v", title, err)
		}
	}

	// A session is one run: its plan describes the device before it ran.
	if _, err := s.Execute(ctx, nil); !errors.Is(err, ErrExecuted) {
		t.Errorf("second Execute = %v, want ErrExecuted", err)
	}

	// The manifest was saved, so planning again finds nothing to do.
	again, err := Prepare(ctx, cfg, dev, books, Options{})
	if err != nil {
		t.Fatalf("prepare again: %v", err)
	}
	if !again.Plan.IsEmpty() || again.Plan.Unchanged != 2 {
		t.Errorf("second plan: %d ops, %d unchanged; want 0 and 2", len(again.Plan.Ops), again.Plan.Unchanged)
	}
}

func TestPrepareChangesNothingOnTheDevice(t *testing.T) {
	cfg, dev, books, card := fixture(t)
	if _, err := Prepare(context.Background(), cfg, dev, books, Options{Prune: true}); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	entries, err := os.ReadDir(card)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("a preview wrote to the card: %v", entries)
	}
	if _, err := os.Stat(cfg.Paths.DeviceStateFile(dev.Nickname)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a preview saved a manifest: %v", err)
	}
}

// A book the reader fetched over the deliveries feed is on the card already,
// under /Shelf. Syncing a shelf that also holds it must not send it again,
// and pruning must not delete it.
func TestSyncLeavesADeliveredBookWhereTheReaderSavedIt(t *testing.T) {
	cfg, dev, books, card := fixture(t)
	ctx := context.Background()
	dev.ReaderAccount = "x4"

	var first *library.Book
	for _, b := range books {
		if b.Title == "First Light" {
			first = b
		}
	}
	data, err := os.ReadFile(first.Path)
	if err != nil {
		t.Fatal(err)
	}
	// What the reader does: save the served bytes under the offered name.
	// A card the reader has written to also has its own cache folder.
	for _, dir := range []string{"Shelf", ".crosspoint"} {
		if err := os.MkdirAll(filepath.Join(card, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	saved := filepath.Join(card, "Shelf", first.DownloadName())
	if err := os.WriteFile(saved, data, 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := kosync.OpenStore(cfg.Paths.ProgressFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateUser("x4", kosync.PasswordKey("pw")); err != nil {
		t.Fatal(err)
	}
	d, _, err := store.EnqueueDelivery("x4", first.SHA256, first.Title, "")
	if err == nil {
		err = store.AckDelivery("x4", d.ID)
	}
	store.Close()
	if err != nil {
		t.Fatal(err)
	}

	lookup := func(sum string) (*library.Book, error) {
		for _, b := range books {
			if b.SHA256 == sum {
				return b, nil
			}
		}
		return nil, nil
	}
	opts := Options{Prune: true, Lookup: lookup}

	s, err := Prepare(ctx, cfg, dev, books, opts)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if _, uploads, deletes, _ := s.Plan.Counts(); uploads != 1 || deletes != 0 || s.Plan.Unchanged != 1 {
		t.Fatalf("uploads %d, deletes %d, unchanged %d; want only Second Wind sent: %v",
			uploads, deletes, s.Plan.Unchanged, s.Plan.Ops)
	}
	if _, err := s.Execute(ctx, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, err := os.Stat(filepath.Join(card, "Books", "Test Author", "First Light.epub")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a second copy was sent: %v", err)
	}

	// Next time, syncing only the other book with --prune: the delivered one
	// stays, and nothing under /Shelf is called an orphan, shelf's own state
	// included.
	var second []*library.Book
	for _, b := range books {
		if b != first {
			second = append(second, b)
		}
	}
	again, err := Prepare(ctx, cfg, dev, second, opts)
	if err != nil {
		t.Fatalf("prepare again: %v", err)
	}
	if !again.Plan.IsEmpty() || len(again.Plan.Orphans) != 0 || len(again.Plan.Warnings) != 0 {
		t.Errorf("second plan: ops %v, orphans %v, warnings %v; want nothing",
			again.Plan.Ops, again.Plan.Orphans, again.Plan.Warnings)
	}
	if _, err := os.Stat(saved); err != nil {
		t.Errorf("the delivered book is gone: %v", err)
	}
}
