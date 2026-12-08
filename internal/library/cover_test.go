package library

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// addCover rewrites the EPUB at p to declare a PNG cover, both the EPUB 2 way
// (a cover meta) and the EPUB 3 way (properties="cover-image").
func addCover(t *testing.T, p string) {
	t.Helper()
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	var img bytes.Buffer
	m := image.NewRGBA(image.Rect(0, 0, 60, 90))
	for i := range m.Pix {
		m.Pix[i] = 0x80
	}
	m.Set(0, 0, color.Black)
	if err := png.Encode(&img, m); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".opf") {
			if err := zw.Copy(f); err != nil {
				t.Fatal(err)
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		var opf bytes.Buffer
		opf.ReadFrom(rc)
		rc.Close()
		s := strings.Replace(opf.String(), "</metadata>", `<meta name="cover" content="cover-img"/></metadata>`, 1)
		s = strings.Replace(s, "</manifest>", `<item id="cover-img" href="cover.png" media-type="image/png" properties="cover-image"/></manifest>`, 1)
		w, _ := zw.Create(f.Name)
		w.Write([]byte(s))
		w, _ = zw.Create(path.Join(path.Dir(f.Name), "cover.png"))
		w.Write(img.Bytes())
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// touch moves a file's mtime so the next scan treats it as changed.
func touch(t *testing.T, p string) {
	t.Helper()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
}

func TestScanExtractsCoversByDefault(t *testing.T) {
	root := t.TempDir()
	with := filepath.Join(root, "with.epub")
	writeEPUB(t, with, "With", "Author", "", 0)
	addCover(t, with)
	without := filepath.Join(root, "without.epub")
	writeEPUB(t, without, "Without", "Author", "", 0)

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err := db.ByPath(with)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Cover) == 0 {
		t.Error("a scan with default options extracted no cover")
	}
	if _, err := jpeg.Decode(bytes.NewReader(b.Cover)); err != nil {
		t.Errorf("stored cover is not a JPEG: %v", err)
	}

	// The book with no cover was still looked at, so no later scan reopens it.
	snap, err := db.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{with, without} {
		if !snap[NormalizePath(p)].CoverChecked {
			t.Errorf("%s: not recorded as checked for a cover", filepath.Base(p))
		}
	}
	if nb, _ := db.ByPath(without); len(nb.Cover) != 0 {
		t.Errorf("book without a cover has %d cover bytes", len(nb.Cover))
	}
}

func TestRescanWithoutCoversKeepsTheCover(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.epub")
	writeEPUB(t, p, "A", "Author", "", 0)
	addCover(t, p)

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	touch(t, p)
	res, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated != 1 {
		t.Fatalf("updated = %d, want the touched file re-indexed", res.Updated)
	}
	if b, _ := db.ByPath(p); len(b.Cover) == 0 {
		t.Error("a rescan that skipped covers erased the stored one")
	}
}

func TestRescanOfAFileWhoseCoverWentClearsIt(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.epub")
	writeEPUB(t, p, "A", "Author", "", 0)
	addCover(t, p)

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	writeEPUB(t, p, "A", "Author", "", 0)
	touch(t, p)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := db.ByPath(p); len(b.Cover) != 0 {
		t.Error("the file no longer has a cover, but the index kept the old one")
	}
}

func TestScanFillsCoversForBooksIndexedWithout(t *testing.T) {
	root := t.TempDir()
	with := filepath.Join(root, "with.epub")
	writeEPUB(t, with, "With", "Author", "", 0)
	addCover(t, with)
	writeEPUB(t, filepath.Join(root, "without.epub"), "Without", "Author", "", 0)

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
		t.Fatal(err)
	}
	if b, _ := db.ByPath(with); len(b.Cover) != 0 {
		t.Fatal("NoCovers extracted a cover")
	}

	// The files are unchanged, so this is the backfill an existing library
	// gets on its first scan after upgrading.
	res, err := db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unchanged != 2 || res.Covers != 1 {
		t.Errorf("unchanged %d, covers %d; want 2 and 1", res.Unchanged, res.Covers)
	}
	if b, _ := db.ByPath(with); len(b.Cover) == 0 {
		t.Error("backfill stored no cover")
	}

	res, err = db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Covers != 0 {
		t.Errorf("a second scan filled %d covers again", res.Covers)
	}
	snap, _ := db.Snapshot()
	for p, st := range snap {
		if !st.CoverChecked {
			t.Errorf("%s: would be reopened on every scan", filepath.Base(p))
		}
	}
}

// A rescan without covers keeps a stored cover only while the file's bytes
// are the same. One whose content changed may have a new cover; keeping the
// old one would also mark it checked, so it would never be looked at again.
func TestRescanWithoutCoversOfAChangedFileForgetsTheCover(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.epub")
	writeEPUB(t, p, "A", "Author", "", 0)
	addCover(t, p)

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	writeEPUB(t, p, "A changed", "Author", "", 0)
	addCover(t, p)
	touch(t, p)
	if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
		t.Fatal(err)
	}
	if b, _ := db.ByPath(p); len(b.Cover) != 0 {
		t.Error("the file changed, but the index kept the old file's cover")
	}
	snap, _ := db.Snapshot()
	if snap[NormalizePath(p)].CoverChecked {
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
	if b, _ := db.ByPath(p); len(b.Cover) == 0 {
		t.Error("the next scan with covers stored no cover")
	}
}
