package sync

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/sroberts/shelf/internal/convert"
	"github.com/sroberts/shelf/internal/device"
	"github.com/sroberts/shelf/internal/kosync"
)

// The reader keys the progress it pushes by the partial-MD5 of the file it
// holds. After optimization that is not the library file's id, so the
// manifest has to record the id of what was actually sent.
func TestManifestRecordsTheDocIDOfTheBytesSent(t *testing.T) {
	// An EPUB source: convert the fixture PDF, then offer the result as a
	// library EPUB so the optimizer rewrites it.
	conv, err := testPreparer(t, false).Prepare(context.Background(), []Candidate{pdfCandidate(t)})
	if err != nil {
		t.Fatal(err)
	}
	epubBytes, err := os.ReadFile(conv.Books[0].UploadPath)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "book.epub")
	if err := os.WriteFile(src, epubBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	srcSum, err := convert.HashFile(src)
	if err != nil {
		t.Fatal(err)
	}

	prepared, err := testPreparer(t, true).Prepare(context.Background(), []Candidate{{
		Path: src, Format: "epub", SHA256: srcSum, Size: int64(len(epubBytes)),
		RelPath: "A. Writer/A Book",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Failed != 0 {
		t.Fatalf("Failed = %d, notes: %v", prepared.Failed, prepared.Notes)
	}
	b := prepared.Books[0]

	sentID, err := kosync.DocumentID(b.UploadPath)
	if err != nil {
		t.Fatal(err)
	}
	srcID, err := kosync.DocumentID(src)
	if err != nil {
		t.Fatal(err)
	}
	if sentID == srcID {
		t.Fatal("the optimized file has the source's document id; the test proves nothing")
	}
	if b.DocID != sentID {
		t.Fatalf("LocalBook.DocID = %q, want the id of the bytes sent %q (source is %q)", b.DocID, sentID, srcID)
	}

	m := NewManifest("x4", "/Books")
	plan := Build(Input{Root: device.NewPath("/Books"), Local: prepared.Books, Manifest: m})
	if _, err := Execute(context.Background(), newFakeTransport(), plan, m, ExecOptions{}); err != nil {
		t.Fatal(err)
	}
	e, ok := m.ByLocalPath()[src]
	if !ok {
		t.Fatal("no manifest entry for the uploaded book")
	}
	if e.DocID != sentID {
		t.Errorf("manifest DocID = %q, want %q", e.DocID, sentID)
	}
}

// A manifest written before document ids were recorded learns them on the
// next sync without re-uploading or moving anything: the bytes on the device
// are the ones prepared this run, so their id is already known.
func TestUnchangedPinnedEntryGetsItsDocIDWithoutAnUpload(t *testing.T) {
	// Pinned somewhere the current template would not put it, so a planner
	// that recomputed the destination would show up as a move or an upload.
	m := manifest(entry("/lib/a.epub", "/Books/Old Name/a.epub", "sha-a", 100))
	b := book("/lib/a.epub", "New Name/a.epub", "sha-a", 100)
	b.DocID = "doc-of-sent-bytes"

	plan := Build(Input{
		Root:     device.NewPath("/Books"),
		Local:    []LocalBook{b},
		Device:   devFiles("/Books/Old Name/a.epub", 100),
		Manifest: m,
	})
	if !plan.IsEmpty() {
		t.Fatalf("planned %v; filling in a document id must not touch the device", plan.Ops)
	}
	if len(plan.DocIDs) != 1 {
		t.Fatalf("DocIDs = %+v, want one update", plan.DocIDs)
	}

	ApplyDocIDs(m, plan.DocIDs)
	e := m.ByLocalPath()["/lib/a.epub"]
	if e.DocID != "doc-of-sent-bytes" {
		t.Errorf("DocID = %q, want it backfilled", e.DocID)
	}
	if e.DevicePath != "/Books/Old Name/a.epub" {
		t.Errorf("DevicePath = %q; a pinned book moved", e.DevicePath)
	}

	// A second run has nothing left to record.
	again := Build(Input{
		Root: device.NewPath("/Books"), Local: []LocalBook{b},
		Device: devFiles("/Books/Old Name/a.epub", 100), Manifest: m,
	})
	if len(again.DocIDs) != 0 {
		t.Errorf("DocIDs = %+v after backfill, want none", again.DocIDs)
	}
}

// An id computed for one set of bytes must not land on an entry describing
// others, or progress would join to the wrong file's position.
func TestApplyDocIDsIgnoresAnEntryWhoseBytesChanged(t *testing.T) {
	m := manifest(entry("/lib/a.epub", "/Books/a.epub", "sha-new", 100))
	ApplyDocIDs(m, []DocIDUpdate{{LocalPath: "/lib/a.epub", SHA256: "sha-old", DocID: "stale"}})
	if got := m.ByLocalPath()["/lib/a.epub"].DocID; got != "" {
		t.Errorf("DocID = %q, want it left empty", got)
	}
}

func TestLoadDocAliasesReadsEveryManifest(t *testing.T) {
	dir := t.TempDir()
	one := manifest(Entry{LocalPath: "/lib/a.epub", DevicePath: "/Books/a.epub", DocID: "id-x4"},
		Entry{LocalPath: "/lib/b.epub", DevicePath: "/Books/b.epub"}) // pre-DocID entry
	two := manifest(Entry{LocalPath: "/lib/a.epub", DevicePath: "/Books/a.epub", DocID: "id-x3"})
	if err := one.Save(filepath.Join(dir, "x4.json")); err != nil {
		t.Fatal(err)
	}
	if err := two.Save(filepath.Join(dir, "x3.json")); err != nil {
		t.Fatal(err)
	}

	a := LoadDocAliases(filepath.Join(dir, "x4.json"), filepath.Join(dir, "x3.json"),
		filepath.Join(dir, "never-synced.json"))

	got := a.IDs("own", "/lib/a.epub")
	if len(got) != 3 || got[0] != "own" || got[1] != "id-x4" || got[2] != "id-x3" {
		t.Errorf("IDs = %v, want [own id-x4 id-x3]", got)
	}
	if got := a.IDs("own-b", "/lib/b.epub"); len(got) != 1 {
		t.Errorf("IDs for an entry with no DocID = %v, want only its own", got)
	}
}
