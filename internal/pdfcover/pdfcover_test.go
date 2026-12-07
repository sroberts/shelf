package pdfcover

import (
	"bytes"
	"errors"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/sroberts/shelf/internal/pdfcover/pdftest"
)

func write(t *testing.T, p pdftest.Page) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "book.pdf")
	if err := pdftest.Write(path, p); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFullPageImageIsTheCover(t *testing.T) {
	path := write(t, pdftest.Page{Width: 432, Height: 648, ImageWidth: 600, ImageHeight: 900})
	thumb, err := Thumbnail(path, 256)
	if err != nil {
		t.Fatal(err)
	}
	img, format, err := image.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" {
		t.Errorf("thumbnail is %s, want jpeg like every other cover", format)
	}
	if b := img.Bounds(); b.Dx() != 256 || b.Dy() != 384 {
		t.Errorf("thumbnail is %dx%d, want 256x384", b.Dx(), b.Dy())
	}
}

// A scanned book carries an invisible OCR layer over each page image. That
// is text, but not text anyone sees, and the scan is still the cover.
func TestScanWithOCRLayerIsACover(t *testing.T) {
	path := write(t, pdftest.Page{Width: 432, Height: 648, ImageWidth: 600, ImageHeight: 900,
		Text: "Moby Dick", TextMode: 3})
	if _, err := Thumbnail(path, 0); err != nil {
		t.Errorf("an OCR'd scan got no cover: %v", err)
	}
}

func TestNoCover(t *testing.T) {
	for name, p := range map[string]pdftest.Page{
		// The real-library false positive: a slide deck's background picture
		// with the title set as text over it.
		"text over a background": {Width: 720, Height: 540, ImageWidth: 1024, ImageHeight: 768,
			Text: "Fuzzing the Phone"},
		"typeset page":        {Width: 612, Height: 792, Text: "Chapter One"},
		"figure, wrong shape": {Width: 612, Height: 792, ImageWidth: 800, ImageHeight: 300},
		"page-shaped icon":    {Width: 612, Height: 792, ImageWidth: 51, ImageHeight: 66},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Thumbnail(write(t, p), 0); !errors.Is(err, ErrNoCover) {
				t.Errorf("err = %v, want ErrNoCover", err)
			}
		})
	}
}

// One bad PDF must not fail a scan of the library, or crash it.
func TestMalformedIsNoCover(t *testing.T) {
	data, err := pdftest.Bytes(pdftest.Page{Width: 432, Height: 648, ImageWidth: 600, ImageHeight: 900})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"empty":     {},
		"not a pdf": []byte("hello"),
		"truncated": data[:len(data)/2],
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad.pdf")
			if err := os.WriteFile(path, body, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Thumbnail(path, 0); err == nil {
				t.Error("a malformed PDF produced a cover")
			}
		})
	}
}

func TestVisibleTextOps(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    int
	}{
		{"plain", "BT /F1 12 Tf (Hello) Tj ET", 1},
		{"array and quote ops", "BT [(A) 10 (B)] TJ (C) ' 1 2 (D) \" ET", 3},
		{"invisible OCR", "BT 3 Tr (Hidden) Tj ET", 0},
		{"clip only", "BT 7 Tr (Hidden) Tj ET", 0},
		{"mode restored by Q", "q BT 3 Tr (a) Tj ET Q BT (b) Tj ET", 1},
		{"operators inside a string", "BT (not Tj or TJ \\) Tj still) Tj ET", 1},
		{"nested parentheses", "BT (a (b) c) Tj ET", 1},
		{"inline image data", "BI /W 4 /H 1 ID \x00Tj\xffTJ EI BT (x) Tj ET", 1},
		{"hex string", "BT <54 6A> Tj ET", 1},
		{"dictionary", "/P << /MCID 0 >> BDC EMC", 0},
		{"comment", "% (x) Tj\n", 0},
	} {
		if got := visibleTextOps([]byte(tc.content)); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}
