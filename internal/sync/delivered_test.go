package sync

import (
	"testing"

	"github.com/sroberts/shelf/internal/device"
)

// Books the reader fetched over the deliveries feed sit under /Shelf, where
// sync never put them. Without pinning, the planner would upload a second
// copy of any that are also on the shelf being synced.

func delivered(local, name, sha string, size int64) Delivered {
	return Delivered{LocalPath: local, SHA256: sha, Size: size, DocID: "doc-" + sha, FileName: name, ConfirmedUnix: 1}
}

func TestPinDeliveredFindsTheFileByNameIgnoringCase(t *testing.T) {
	m := manifest()
	listing := devFiles(
		"/Shelf/le guin - earthsea.epub", 100,
		"/Shelf/manifest.json", 100, // shelf's own state, same size: must not be taken
	)
	got := PinDelivered(m, listing, []Delivered{delivered("/lib/e.epub", "Le Guin - Earthsea.epub", "aaa", 100)})

	if len(m.Entries) != 1 {
		t.Fatalf("entries = %+v", m.Entries)
	}
	e := m.Entries[0]
	if e.DevicePath != "/Shelf/le guin - earthsea.epub" || !e.Delivered || e.SHA256 != "aaa" ||
		e.DocID != "doc-aaa" || e.DeviceSize != 100 {
		t.Errorf("entry = %+v", e)
	}
	if len(got) != 1 {
		t.Errorf("returned %v, want only the pinned book: shelf's state files must stay out of the plan", got)
	}
}

func TestPinDeliveredFallsBackToTheOnlyFileOfThatSize(t *testing.T) {
	// The reader shortened the name on its side.
	m := manifest()
	listing := devFiles("/Shelf/Le Guin - Earthsea_.epub", 100, "/Shelf/other.epub", 200)
	PinDelivered(m, listing, []Delivered{delivered("/lib/e.epub", "Le Guin - Earthsea?.epub", "aaa", 100)})
	if len(m.Entries) != 1 || m.Entries[0].DevicePath != "/Shelf/Le Guin - Earthsea_.epub" {
		t.Errorf("entries = %+v", m.Entries)
	}
}

func TestPinDeliveredDoesNotGuessBetweenTwoFiles(t *testing.T) {
	m := manifest()
	listing := devFiles("/Shelf/x.epub", 100, "/Shelf/y.epub", 100)
	PinDelivered(m, listing, []Delivered{delivered("/lib/e.epub", "Earthsea.epub", "aaa", 100)})
	if len(m.Entries) != 0 {
		t.Errorf("pinned %+v from two equally likely files", m.Entries)
	}
}

func TestPinDeliveredLeavesASyncedBookWhereItIs(t *testing.T) {
	m := manifest(entry("/lib/e.epub", "/Books/Earthsea.epub", "aaa", 100))
	listing := devFiles("/Shelf/Earthsea.epub", 100)
	got := PinDelivered(m, listing, []Delivered{delivered("/lib/e.epub", "Earthsea.epub", "aaa", 100)})
	if len(m.Entries) != 1 || m.Entries[0].DevicePath != "/Books/Earthsea.epub" || len(got) != 0 {
		t.Errorf("entries = %+v, returned %v", m.Entries, got)
	}
}

func TestPinDeliveredForgetsOneDeletedOnTheReader(t *testing.T) {
	gone := entry("/lib/e.epub", "/Shelf/Earthsea.epub", "aaa", 100)
	gone.Delivered = true
	kept := entry("/lib/k.epub", "/Shelf/Kept.epub", "kkk", 50)
	kept.Delivered = true
	m := manifest(gone, kept)

	got := PinDelivered(m, devFiles("/Shelf/Kept.epub", 50), []Delivered{
		delivered("/lib/e.epub", "Earthsea.epub", "aaa", 100),
		delivered("/lib/k.epub", "Kept.epub", "kkk", 50),
	})
	if len(m.Entries) != 1 || m.Entries[0].LocalPath != "/lib/k.epub" {
		t.Errorf("entries = %+v, want only the book still on the card", m.Entries)
	}
	if _, ok := got[device.NewPath("/Shelf/Kept.epub")]; !ok || len(got) != 1 {
		t.Errorf("returned %v", got)
	}
}

func TestPlanKeepsADeliveredBookInPlace(t *testing.T) {
	// The same book is on the shelf being synced, optimized for this device:
	// the prepared bytes differ from the library file the reader fetched.
	b := book("/lib/e.epub", "Le Guin/Earthsea.epub", "optimized", 90)
	b.SourceSHA256 = "aaa"
	b.DocID = "doc-optimized"
	m := manifest()
	listing := devFiles("/Shelf/Le Guin - Earthsea.epub", 100)
	pinned := PinDelivered(m, listing, []Delivered{delivered("/lib/e.epub", "Le Guin - Earthsea.epub", "aaa", 100)})

	files := withDirs(devFiles(), "/Books")
	for p, e := range pinned {
		files[p] = e
	}
	plan := Build(Input{Root: device.NewPath("/Books"), Local: []LocalBook{b}, Device: files, Manifest: m})

	if len(plan.Ops) != 0 || plan.Unchanged != 1 {
		t.Errorf("ops:\n%s\nunchanged %d; want the delivered copy left alone", formatOps(plan.Ops), plan.Unchanged)
	}
	if len(plan.DocIDs) != 0 {
		t.Errorf("doc ids %+v: the delivered copy's id is the library file's, not the optimized bytes'", plan.DocIDs)
	}
}

func TestPruneNeverDeletesADeliveredBook(t *testing.T) {
	// Not on the shelf being synced, and --prune is on.
	e := entry("/lib/e.epub", "/Shelf/Earthsea.epub", "aaa", 100)
	e.Delivered = true
	files := withDirs(devFiles("/Shelf/Earthsea.epub", 100), "/Books")

	plan := Build(Input{
		Root: device.NewPath("/Books"), Device: files, Manifest: manifest(e),
		Options: Options{Prune: true},
	})
	if len(plan.Ops) != 0 || len(plan.Warnings) != 0 || len(plan.Orphans) != 0 || len(plan.Drops) != 0 {
		t.Errorf("ops:\n%s\nwarnings %v, orphans %v, drops %v; want nothing",
			formatOps(plan.Ops), plan.Warnings, plan.Orphans, plan.Drops)
	}
}
