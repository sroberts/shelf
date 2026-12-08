package cover

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"github.com/sroberts/shelf/internal/cover/pdftest"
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
	thumb, err := PDFThumbnail(path, 256)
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
	if _, err := PDFThumbnail(path, 0); err != nil {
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
			if _, err := PDFThumbnail(write(t, p), 0); !errors.Is(err, ErrNoCover) {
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
			if _, err := PDFThumbnail(path, 0); err == nil {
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

// A page's resources may list pictures it never draws: inherited from the
// page tree, some producers hang every page's scan off one dictionary. Only
// what page 1 draws can be its cover, or a book gets a random interior page.
func TestOnlyWhatPageOneDrawsCounts(t *testing.T) {
	undrawn := write(t, pdftest.Page{Width: 432, Height: 648, InheritResources: true,
		ImageWidth: 800, ImageHeight: 300, UndrawnWidth: 600, UndrawnHeight: 900})
	if _, err := PDFThumbnail(undrawn, 0); !errors.Is(err, ErrNoCover) {
		t.Errorf("a page-shaped picture the page never draws became the cover: err = %v", err)
	}

	inherited := write(t, pdftest.Page{Width: 432, Height: 648, InheritResources: true,
		ImageWidth: 600, ImageHeight: 900})
	if _, err := PDFThumbnail(inherited, 0); err != nil {
		t.Errorf("a full-page picture drawn from inherited resources got no cover: %v", err)
	}
}

// A portrait scan stored landscape with /Rotate 90 draws a landscape picture
// across a landscape box. It is a cover, and its thumbnail stands upright.
func TestRotatedScanIsTurnedUpright(t *testing.T) {
	path := write(t, pdftest.Page{Width: 792, Height: 612, Rotate: 90, ImageWidth: 1100, ImageHeight: 850})
	thumb, err := PDFThumbnail(path, 256)
	if err != nil {
		t.Fatalf("a rotated scan got no cover: %v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if b.Dx() != 256 || b.Dy() <= b.Dx() {
		t.Fatalf("thumbnail is %dx%d, want 256 wide and portrait", b.Dx(), b.Dy())
	}
	// Turned a quarter clockwise, the picture's top half is on the right.
	right := img.At(b.Dx()*3/4, b.Dy()/2)
	left := img.At(b.Dx()/4, b.Dy()/2)
	if !near(right, pdftest.Top) || !near(left, pdftest.Bottom) {
		t.Errorf("thumbnail is not turned clockwise: left %v, right %v", left, right)
	}
}

func near(c color.Color, want color.RGBA) bool {
	r, g, b, _ := c.RGBA()
	d := func(a uint32, b uint8) int {
		v := int(a>>8) - int(b)
		if v < 0 {
			return -v
		}
		return v
	}
	return d(r, want.R) < 40 && d(g, want.G) < 40 && d(b, want.B) < 40
}

// The dictionary's size passes the pixel cap, but the JPEG's own header,
// which is what the decoder believes, claims billions of pixels. Decoding it
// would take a scan, and under a supervisor the whole server, down.
func TestJPEGHeaderLargerThanItsDictionaryIsRefused(t *testing.T) {
	path := write(t, pdftest.Page{Width: 432, Height: 648, ImageWidth: 600, ImageHeight: 900,
		HeaderWidth: 40000, HeaderHeight: 60000})
	if _, err := PDFThumbnail(path, 0); !errors.Is(err, ErrNoCover) {
		t.Errorf("err = %v, want ErrNoCover", err)
	}
}

// Print or copy restrictions are an owner password, and a published ebook
// often has one. It opens without a password, so its cover can be read.
// A PDF that needs a password to open has no cover shelf can read.
func TestEncryptedPDFs(t *testing.T) {
	data, err := pdftest.Bytes(pdftest.Page{Width: 432, Height: 648, ImageWidth: 600, ImageHeight: 900})
	if err != nil {
		t.Fatal(err)
	}
	encrypt := func(user string) string {
		var out bytes.Buffer
		conf := model.NewAESConfiguration(user, "owner-secret", 256)
		if err := api.Encrypt(bytes.NewReader(data), &out, conf); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "locked.pdf")
		if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, err := PDFThumbnail(encrypt(""), 0); err != nil {
		t.Errorf("an owner-password PDF got no cover: %v", err)
	}
	if _, err := PDFThumbnail(encrypt("user-secret"), 0); !errors.Is(err, ErrNoCover) {
		t.Errorf("a PDF needing a password: err = %v, want ErrNoCover", err)
	}
}
