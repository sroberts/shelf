package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// coveredEPUBBytes is a minimal EPUB 3 whose manifest declares a PNG
// cover-image. writeEPUB's books have none, which is the case issue #55 is
// about: the index rarely had a cover to show.
func coveredEPUBBytes(t *testing.T, title, author string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 60, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 60; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 60, B: 120, A: 255})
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
    <dc:creator>%s</dc:creator>
    <dc:identifier id="id">urn:uuid:%s</dc:identifier>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>
    <item id="art" href="art.png" media-type="image/png" properties="cover-image"/>
  </manifest>
  <spine><itemref idref="c1"/></spine>
</package>`, title, author, title)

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
	for _, e := range []struct {
		name string
		body []byte
	}{
		{"META-INF/container.xml", []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`)},
		{"OEBPS/content.opf", []byte(opf)},
		{"OEBPS/c1.xhtml", []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><head><title>c</title></head><body><p>Text.</p></body></html>`)},
		{"OEBPS/art.png", cover.Bytes()},
	} {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(e.body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUploadedBookHasItsCover(t *testing.T) {
	f := newRealFixture(t)
	resp, res := upload(t, f, map[string][]byte{"dune.epub": coveredEPUBBytes(t, "Dune", "Frank Herbert")})
	if resp.StatusCode != 200 || len(res.Imported) != 1 {
		t.Fatalf("upload: %d %+v", resp.StatusCode, res)
	}
	if !res.Imported[0].HasCover {
		t.Error("an uploaded EPUB that declares a cover came back with has_cover false")
	}
	b := f.book(t, "Dune")
	if resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/cover", b.ID), "", ""); resp.StatusCode != 200 {
		t.Errorf("cover: %d, want 200", resp.StatusCode)
	}
}

// A metadata edit rewrites the EPUB and rescans its folder. It used to rescan
// without covers, and the upsert wrote NULL over the one already stored.
func TestPatchBookKeepsItsCover(t *testing.T) {
	f := newRealFixture(t)
	if resp, res := upload(t, f, map[string][]byte{"dune.epub": coveredEPUBBytes(t, "Dune", "Frank Herbert")}); resp.StatusCode != 200 || len(res.Imported) != 1 {
		t.Fatalf("upload: %d %+v", resp.StatusCode, res)
	}
	before := f.book(t, "Dune")
	if !before.HasCover() {
		t.Fatal("precondition: the uploaded book has no cover")
	}

	resp, body := f.do(t, "PATCH", fmt.Sprintf("/v1/books/%d", before.ID), "application/json", `{"title":"Dune Messiah"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("patch: %d %s", resp.StatusCode, body)
	}
	var got Book
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Title != "Dune Messiah" {
		t.Errorf("title = %q", got.Title)
	}
	if !got.HasCover {
		t.Error("editing a book's metadata removed its cover")
	}
}

// The web UI's cover URL carries the book's hash, so it can be cached for
// good; any other URL must still be revalidated, since an edit keeps the id.
func TestCoverIsCachedOnlyUnderItsHash(t *testing.T) {
	f := newRealFixture(t)
	resp, res := upload(t, f, map[string][]byte{"dune.epub": coveredEPUBBytes(t, "Dune", "Frank Herbert")})
	if resp.StatusCode != 200 || len(res.Imported) != 1 {
		t.Fatalf("upload: %d %+v", resp.StatusCode, res)
	}
	id := res.Imported[0].ID
	_, body := f.do(t, "GET", fmt.Sprintf("/v1/books/%d", id), "", "")
	var b Book
	json.Unmarshal(body, &b)
	// The cover is 60x90; whatever the thumbnail's size, its shape is 2:3.
	if b.CoverWidth == 0 || b.CoverWidth*3 != b.CoverHeight*2 {
		t.Errorf("cover size %dx%d, want a 2:3 size", b.CoverWidth, b.CoverHeight)
	}

	for _, c := range []struct{ query, want string }{
		{"?v=" + b.SHA256[:12], "private, max-age=31536000, immutable"},
		{"", "private, no-cache"},
		{"?v=000000000000", "private, no-cache"},
		{"?v=" + b.SHA256[:4], "private, no-cache"},
	} {
		resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/cover%s", id, c.query), "", "")
		if got := resp.Header.Get("Cache-Control"); resp.StatusCode != 200 || got != c.want {
			t.Errorf("cover%s: %d %q, want 200 %q", c.query, resp.StatusCode, got, c.want)
		}
	}
}
