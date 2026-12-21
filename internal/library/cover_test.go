package library

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sroberts/shelf/internal/cover/pdftest"
)

// writeCoveredEPUB creates a minimal EPUB 3 whose manifest declares a PNG
// cover-image, so scans have something to extract.
func writeCoveredEPUB(t *testing.T, path, title string) {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, 60, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 60; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 40, B: 40, A: 255})
		}
	}
	var cover bytes.Buffer
	if err := png.Encode(&cover, img); err != nil {
		t.Fatal(err)
	}

	opf := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>%s</dc:title>
    <dc:creator>Author</dc:creator>
    <dc:identifier id="id">urn:uuid:%s</dc:identifier>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="c1" href="c1.html" media-type="application/xhtml+xml"/>
    <item id="img" href="art.png" media-type="image/png" properties="cover-image"/>
  </manifest>
  <spine><itemref idref="c1"/></spine>
</package>`, title, title)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mt := []byte("application/epub+zip")
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name: "mimetype", Method: zip.Store, CRC32: crc32.ChecksumIEEE(mt),
		CompressedSize64: uint64(len(mt)), UncompressedSize64: uint64(len(mt)),
	})
	if err != nil {
		t.Fatal(err)
	}
	w.Write(mt)
	for name, body := range map[string][]byte{
		"META-INF/container.xml": []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`),
		"OEBPS/content.opf": []byte(opf),
		"OEBPS/c1.html":     []byte("<html><body><p>text</p></body></html>"),
		"OEBPS/art.png":     cover.Bytes(),
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func coverOfPath(t *testing.T, db *DB, path string) []byte {
	t.Helper()
	b, err := db.ByPath(path)
	if err != nil {
		t.Fatal(err)
	}
	img, typ, err := db.Cover(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if (len(img) > 0) != b.HasCover() || (typ != "") != b.HasCover() {
		t.Errorf("listing says HasCover=%v (type %q), the cover read %d bytes of %q",
			b.HasCover(), b.CoverType, len(img), typ)
	}
	return img
}

func coverUnknown(t *testing.T, db *DB, path string) bool {
	t.Helper()
	snap, err := db.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	st, ok := snap[NormalizePath(path)]
	if !ok {
		t.Fatalf("%s is not indexed", path)
	}
	return st.CoverUnknown
}

// Covers are no longer opt-in: a plain scan, which is what serve, uploads,
// mail and import all run, must extract them.
func TestDefaultScanExtractsCover(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.epub")
	writeCoveredEPUB(t, path, "Covered")

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	cover := coverOfPath(t, db, path)
	if len(cover) == 0 {
		t.Fatal("a default scan stored no cover for an EPUB that declares one")
	}
	if _, _, err := image.Decode(bytes.NewReader(cover)); err != nil {
		t.Errorf("stored cover does not decode: %v", err)
	}
}

// The bug from issue #55: a metadata edit rewrites the file and rescans it.
// A rescan that skipped covers used to write NULL over the stored one. A
// deep rescan re-reads every file, so this takes the full index path with
// the same bytes, which must keep the cover. (A file whose bytes changed
// forgets it instead: TestRescanWithoutCoversOfAChangedFileForgetsTheCover.)
func TestRescanWithoutCoversKeepsCover(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.epub")
	writeCoveredEPUB(t, path, "Covered")

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	res, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true, Deep: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unchanged != 0 {
		t.Fatalf("expected the deep scan to re-index the file, got %+v", res)
	}
	if len(coverOfPath(t, db, path)) == 0 {
		t.Error("a rescan without covers erased the stored cover")
	}
}

// When covers are extracted and the new file has none, the old cover goes:
// keeping it would show art that is no longer in the book.
func TestRescanWithCoversReplacesCover(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.epub")
	writeCoveredEPUB(t, path, "Covered")

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	writeEPUB(t, path, "Bare", "Author", "", 0)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	if cover := coverOfPath(t, db, path); len(cover) != 0 {
		t.Error("a cover-extracting rescan kept a cover the file no longer has")
	}
	if coverUnknown(t, db, path) {
		t.Error("a book checked for a cover was left marked as never checked")
	}
}

// A library indexed while covers were opt-in has unchanged files with NULL
// covers. The next default scan fills them in without re-indexing the book,
// and records a coverless book so it is not reopened on every scan after.
func TestScanBackfillsCoversOnce(t *testing.T) {
	root := t.TempDir()
	covered := filepath.Join(root, "covered.epub")
	bare := filepath.Join(root, "bare.epub")
	writeCoveredEPUB(t, covered, "Covered")
	writeEPUB(t, bare, "Bare", "Author", "", 0)

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
		t.Fatal(err)
	}
	if !coverUnknown(t, db, covered) || !coverUnknown(t, db, bare) {
		t.Fatal("a scan without covers should leave covers marked as never checked")
	}

	res, err := db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unchanged != 2 || res.Updated != 0 {
		t.Errorf("the backfill must not re-index unchanged books: %+v", res)
	}
	if res.Covers != 1 {
		t.Errorf("Covers = %d, want 1", res.Covers)
	}
	if len(coverOfPath(t, db, covered)) == 0 {
		t.Error("the backfill did not store the cover")
	}
	if coverUnknown(t, db, bare) {
		t.Error("a coverless book stays marked unchecked and will be reopened by every scan")
	}

	res, err = db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Covers != 0 {
		t.Errorf("a second scan filled %d covers again", res.Covers)
	}
}

// --no-covers must not start a backfill either.
func TestNoCoversSkipsBackfill(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.epub")
	writeCoveredEPUB(t, path, "Covered")

	db := openTestDB(t)
	for i := 0; i < 2; i++ {
		if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
			t.Fatal(err)
		}
	}
	if len(coverOfPath(t, db, path)) != 0 {
		t.Error("a --no-covers scan extracted a cover")
	}
}

// A listing must not carry cover bytes. With covers on by default, reading
// cover_blob for every row made `shelf ls` on 706 books twenty times slower
// and held the whole library's art in memory to answer "has a cover?".
func TestListingsCarryNoCoverBytes(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.epub")
	writeCoveredEPUB(t, path, "Covered")

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	all, err := db.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("listed %d books", len(all))
	}
	b := all[0]
	if b.Cover != nil {
		t.Errorf("a listing carried %d cover bytes", len(b.Cover))
	}
	if b.CoverType != "image/jpeg" {
		t.Errorf("CoverType = %q, want image/jpeg", b.CoverType)
	}
	img, typ, err := db.Cover(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if typ != "image/jpeg" || len(img) < 3 || img[0] != 0xFF || img[1] != 0xD8 {
		t.Errorf("Cover returned %d bytes of %q, want a JPEG", len(img), typ)
	}
}

// Indexes backfilled before thumbnails were JPEG hold PNG. Those stay valid
// and keep their real type rather than being relabelled.
func TestOlderPNGCoverKeepsItsType(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 6))); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t)
	b := &Book{SHA256: "ab", Path: "/lib/old.epub", Format: FormatEPUB, Title: "Old", Cover: buf.Bytes()}
	if err := db.Upsert(b); err != nil {
		t.Fatal(err)
	}
	got, err := db.ByID(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CoverType != "image/png" {
		t.Errorf("CoverType = %q, want image/png", got.CoverType)
	}
	if img, typ, err := db.Cover(b.ID); err != nil || typ != "image/png" || !bytes.Equal(img, buf.Bytes()) {
		t.Errorf("Cover = %d bytes, %q, %v", len(img), typ, err)
	}
}

func TestCoverOfAMissingBookIsNotFound(t *testing.T) {
	db := openTestDB(t)
	if _, _, err := db.Cover(999); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func writePDF(t *testing.T, path string, p pdftest.Page) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := pdftest.Write(path, p); err != nil {
		t.Fatal(err)
	}
}

// A PDF whose page 1 is a page-sized picture, a scan or an exported ebook,
// gets that picture as its cover. A typeset PDF is recorded as checked and
// coverless, so it is not reopened by every scan.
func TestScanExtractsPDFCovers(t *testing.T) {
	root := t.TempDir()
	scan := filepath.Join(root, "scan.pdf")
	paper := filepath.Join(root, "paper.pdf")
	writePDF(t, scan, pdftest.Page{Width: 432, Height: 648, ImageWidth: 600, ImageHeight: 900})
	writePDF(t, paper, pdftest.Page{Width: 612, Height: 792, Text: "Abstract"})

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	cover := coverOfPath(t, db, scan)
	if len(cover) == 0 {
		t.Fatal("a PDF whose first page is a picture got no cover")
	}
	if _, format, err := image.Decode(bytes.NewReader(cover)); err != nil || format != "jpeg" {
		t.Errorf("stored PDF cover is %q, %v; want a JPEG thumbnail", format, err)
	}
	if len(coverOfPath(t, db, paper)) != 0 {
		t.Error("a typeset PDF got a cover")
	}
	if coverUnknown(t, db, paper) {
		t.Error("a typeset PDF was left marked as never checked")
	}
}

// PDFs indexed before they had covers are backfilled like EPUBs were.
func TestScanBackfillsPDFCovers(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scan.pdf")
	writePDF(t, path, pdftest.Page{Width: 432, Height: 648, ImageWidth: 600, ImageHeight: 900})

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
		t.Fatal(err)
	}
	if !coverUnknown(t, db, path) {
		t.Fatal("a scan without covers should leave the PDF's cover unchecked")
	}
	res, err := db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Covers != 1 || res.Updated != 0 {
		t.Errorf("want one cover filled without re-indexing, got %+v", res)
	}
	if len(coverOfPath(t, db, path)) == 0 {
		t.Error("the backfill did not store the PDF's cover")
	}
}

// TXT and XTC have no cover shelf can read, so the backfill must not reopen
// them on every scan looking for one.
func TestBackfillSkipsFormatsWithoutCovers(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db := openTestDB(t)
	for i := 0; i < 2; i++ {
		res, err := db.Scan(context.Background(), root, ScanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Covers != 0 || len(res.Errors) != 0 {
			t.Errorf("scan %d: %+v", i, res)
		}
	}
}

// A book replaced by a file whose metadata will not parse has no cover shelf
// can read. Keeping the old file's cover would show the wrong book's art, and
// for good: a stored cover is never looked for again.
func TestUnreadableReplacementClearsTheCover(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.epub")
	writeCoveredEPUB(t, path, "Covered")

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a zip at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(coverOfPath(t, db, path)) != 0 {
		t.Error("an unreadable replacement kept the old file's cover")
	}
	if coverUnknown(t, db, path) {
		t.Error("an unreadable replacement was left marked as never checked")
	}
}

// The rescan after an edit or upload covers one folder, and a request waits
// on it. It indexes what changed, covers included, but leaves the backfill of
// the folder's unchanged books to a full scan.
func TestNoBackfillLeavesUnchangedBooksForAFullScan(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "old.epub")
	writeCoveredEPUB(t, old, "Old")

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
		t.Fatal(err)
	}
	added := filepath.Join(root, "new.epub")
	writeCoveredEPUB(t, added, "New")

	res, err := db.Scan(context.Background(), root, ScanOptions{NoBackfill: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Covers != 0 || !coverUnknown(t, db, old) {
		t.Errorf("a NoBackfill rescan backfilled an unchanged book: %+v", res)
	}
	if len(coverOfPath(t, db, added)) == 0 {
		t.Error("a NoBackfill rescan stored no cover for the book that changed")
	}

	res, err = db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Covers != 1 || len(coverOfPath(t, db, old)) == 0 {
		t.Errorf("the full scan after it did not backfill: %+v", res)
	}
}

// A rescan without covers keeps a stored cover only while the file's bytes
// are the same. One whose content changed may have a new cover; keeping the
// old one would also mark it checked, so it would never be looked at again.
func TestRescanWithoutCoversOfAChangedFileForgetsTheCover(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.epub")
	writeCoveredEPUB(t, p, "A")

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	writeCoveredEPUB(t, p, "A changed")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
		t.Fatal(err)
	}
	if len(coverOfPath(t, db, p)) != 0 {
		t.Error("the file changed, but the index kept the old file's cover")
	}
	if !coverUnknown(t, db, p) {
		t.Fatal("a changed file not looked at for a cover is recorded as checked")
	}

	// Unchanged since, so this is the backfill path, not a re-index.
	res, err := db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Covers != 1 {
		t.Errorf("covers = %d, want the next scan with covers to look again", res.Covers)
	}
	if len(coverOfPath(t, db, p)) == 0 {
		t.Error("the next scan with covers stored no cover")
	}
}

func TestCoverSizeIsStoredAndRead(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 30, 50))); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t)
	covered := &Book{SHA256: "ab", Path: "/lib/a.epub", Format: FormatEPUB, Title: "A", Cover: buf.Bytes()}
	bare := &Book{SHA256: "cd", Path: "/lib/b.epub", Format: FormatEPUB, Title: "B", Cover: []byte{}}
	for _, b := range []*Book{covered, bare} {
		if err := db.Upsert(b); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := db.ByID(covered.ID); got.CoverWidth != 30 || got.CoverHeight != 50 {
		t.Errorf("covered: %dx%d, want 30x50", got.CoverWidth, got.CoverHeight)
	}
	if got, _ := db.ByID(bare.ID); got.CoverWidth != 0 || got.CoverHeight != 0 {
		t.Errorf("coverless: %dx%d, want 0x0", got.CoverWidth, got.CoverHeight)
	}
	// A rescan that skipped covers keeps the size with the cover.
	again := *covered
	again.Cover = nil
	if err := db.Upsert(&again); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ByID(covered.ID); got.CoverWidth != 30 {
		t.Errorf("after a rescan without covers: width %d, want 30", got.CoverWidth)
	}
}

// Version 2 indexes predate the cover size. Opening one migrates it in place
// rather than rebuilding it: a rebuild would empty shelf_members until the
// next scan (issue 57) and re-read every cover.
func TestVersion2IndexIsMigratedInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 64))); err != nil {
		t.Fatal(err)
	}
	b := &Book{SHA256: "ab", Path: "/lib/a.epub", Format: FormatEPUB, Title: "A", Cover: buf.Bytes()}
	if err := db.Upsert(b); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateShelf(Shelf{Name: "Keep", Kind: KindManual}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddToShelf("Keep", []string{b.Path}); err != nil {
		t.Fatal(err)
	}
	// Wind the file back to version 2.
	for _, q := range []string{
		`ALTER TABLE books DROP COLUMN cover_w`,
		`ALTER TABLE books DROP COLUMN cover_h`,
		`ALTER TABLE shelves DROP COLUMN deliver_to`,
		`PRAGMA user_version=2`,
	} {
		if _, err := db.sql.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	db.sql.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != schemaVersion {
		t.Errorf("user_version = %d, want %d", v, schemaVersion)
	}
	got, err := db.ByID(b.ID)
	if err != nil {
		t.Fatalf("the book did not survive the migration: %v", err)
	}
	if got.CoverWidth != 40 || got.CoverHeight != 64 {
		t.Errorf("migrated cover size %dx%d, want 40x64", got.CoverWidth, got.CoverHeight)
	}
	if books, err := db.ShelfBooks("Keep"); err != nil || len(books) != 1 {
		t.Errorf("shelf after migration: %d books, %v; want the one it had", len(books), err)
	}
}
