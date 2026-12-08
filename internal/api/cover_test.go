package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"path"
	"strings"
	"testing"
)

// epubWithCover is an EPUB that declares a PNG cover the EPUB 3 way.
func epubWithCover(t *testing.T, title, author string) []byte {
	t.Helper()
	src := epubBytes(t, title, author)
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		t.Fatal(err)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewGray(image.Rect(0, 0, 60, 90))); err != nil {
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
		rc, _ := f.Open()
		var opf bytes.Buffer
		opf.ReadFrom(rc)
		rc.Close()
		s := strings.Replace(opf.String(), "</manifest>",
			`<item id="cover-img" href="cover.png" media-type="image/png" properties="cover-image"/></manifest>`, 1)
		w, _ := zw.Create(f.Name)
		w.Write([]byte(s))
		w, _ = zw.Create(path.Join(path.Dir(f.Name), "cover.png"))
		w.Write(img.Bytes())
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUploadedBookHasItsCoverAndAnEditKeepsIt(t *testing.T) {
	f := newRealFixture(t)
	resp, res := upload(t, f, map[string][]byte{"dune.epub": epubWithCover(t, "Dune", "Frank Herbert")})
	if resp.StatusCode != 200 || len(res.Imported) != 1 {
		t.Fatalf("upload: %d %+v", resp.StatusCode, res)
	}
	id := res.Imported[0].ID

	book := func() Book {
		t.Helper()
		_, body := f.do(t, "GET", fmt.Sprintf("/v1/books/%d", id), "", "")
		var b Book
		json.Unmarshal(body, &b)
		return b
	}
	if !book().HasCover {
		t.Fatal("an uploaded EPUB with a cover has has_cover false")
	}
	if resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/cover", id), "", ""); resp.StatusCode != 200 {
		t.Errorf("cover: %d, want 200", resp.StatusCode)
	}

	if resp, body := f.do(t, "PATCH", fmt.Sprintf("/v1/books/%d", id), "application/json", `{"title":"Dune Messiah"}`); resp.StatusCode != 200 {
		t.Fatalf("patch: %d %s", resp.StatusCode, body)
	}
	if b := book(); b.Title != "Dune Messiah" || !b.HasCover {
		t.Errorf("after an edit: title %q, has_cover %v; the edit must keep the cover", b.Title, b.HasCover)
	}
}
