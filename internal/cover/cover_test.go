package cover

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// xtcFile builds an XTC whose first page is the given page record, with the
// page table at tableOff (56 for current files, 48 for legacy ones).
func xtcFile(containerMagic uint32, tableOff int, page []byte) []byte {
	le := binary.LittleEndian
	buf := make([]byte, tableOff+pageEntrySize)
	le.PutUint32(buf[0:], containerMagic)
	buf[4] = 1
	le.PutUint16(buf[6:], 1)
	le.PutUint64(buf[0x18:], uint64(tableOff))
	le.PutUint64(buf[0x20:], uint64(len(buf)))
	le.PutUint64(buf[tableOff:], uint64(len(buf)))
	le.PutUint32(buf[tableOff+8:], uint32(len(page)))
	return append(buf, page...)
}

func pageRecord(magic uint32, w, h int, data []byte) []byte {
	le := binary.LittleEndian
	hdr := make([]byte, pageHeaderSize)
	le.PutUint32(hdr[0:], magic)
	le.PutUint16(hdr[4:], uint16(w))
	le.PutUint16(hdr[6:], uint16(h))
	le.PutUint32(hdr[0x0A:], uint32(len(data)))
	return append(hdr, data...)
}

func gray(t *testing.T, img image.Image, x, y int) uint8 {
	t.Helper()
	return color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y
}

func TestXTCOneBitPage(t *testing.T) {
	// 10x2: row 0 is all white except x=1; row 1 is all black.
	// Each row is two bytes, the last six bits padding.
	data := []byte{0b10111111, 0b11000000, 0, 0}
	img, err := readXTC(bytes.NewReader(xtcFile(xtcMagic, xtcHeaderSize, pageRecord(xtgMagic, 10, 2, data))), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 10 || b.Dy() != 2 {
		t.Fatalf("bounds %v", b)
	}
	for _, c := range []struct {
		x, y int
		want uint8
	}{{0, 0, 0xFF}, {1, 0, 0}, {9, 0, 0xFF}, {0, 1, 0}, {9, 1, 0}} {
		if got := gray(t, img, c.x, c.y); got != c.want {
			t.Errorf("(%d,%d) = %#x, want %#x", c.x, c.y, got, c.want)
		}
	}
}

func TestXTCTwoBitPageReadsColumnsRightToLeft(t *testing.T) {
	// 2x8: one byte per column per plane. Stored column 0 is the rightmost.
	// Rightmost column, top pixel: value 3 (black); next: 1 (dark grey).
	// Leftmost column, top pixel: value 2 (light grey); the rest white.
	plane1 := []byte{0b10000000, 0b10000000} // [stored col 0 = right, stored col 1 = left]
	plane2 := []byte{0b11000000, 0b00000000}
	page := pageRecord(xthMagic, 2, 8, append(plane1, plane2...))
	// A 1-bit container around 2-bit pages: the page decides.
	img, err := readXTC(bytes.NewReader(xtcFile(xtcMagic, xtcLegacyHeader, page)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		x, y int
		want uint8
	}{{1, 0, 0x00}, {1, 1, 0x55}, {0, 0, 0xAA}, {0, 1, 0xFF}, {1, 7, 0xFF}} {
		if got := gray(t, img, c.x, c.y); got != c.want {
			t.Errorf("(%d,%d) = %#x, want %#x", c.x, c.y, got, c.want)
		}
	}
}

func TestXTCRejectsDamageWithoutPanicking(t *testing.T) {
	good := xtcFile(xtcMagic, xtcHeaderSize, pageRecord(xtgMagic, 8, 1, []byte{0xFF}))
	le := binary.LittleEndian
	mutate := func(f func(b []byte)) []byte {
		b := bytes.Clone(good)
		f(b)
		return b
	}
	for name, data := range map[string][]byte{
		"short":            good[:20],
		"wrong magic":      mutate(func(b []byte) { copy(b, "PK\x03\x04") }),
		"table past end":   mutate(func(b []byte) { le.PutUint64(b[0x18:], 1<<40) }),
		"page past end":    mutate(func(b []byte) { le.PutUint64(b[xtcHeaderSize:], 1<<40) }),
		"huge page":        mutate(func(b []byte) { le.PutUint16(b[len(b)-pageHeaderSize-1+4:], 60000) }),
		"size mismatch":    mutate(func(b []byte) { le.PutUint32(b[len(b)-pageHeaderSize-1+0x0A:], 99) }),
		"unknown page":     mutate(func(b []byte) { le.PutUint32(b[len(b)-pageHeaderSize-1:], 0x12345678) }),
		"data past end":    good[:len(good)-1],
		"page table empty": mutate(func(b []byte) { le.PutUint64(b[0x18:], 0) }),
	} {
		if _, err := readXTC(bytes.NewReader(data), int64(len(data))); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x40
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pdfOf writes a PDF with one page per image.
func pdfOf(t *testing.T, imgs ...[]byte) string {
	t.Helper()
	var rs []io.Reader
	for _, b := range imgs {
		rs = append(rs, bytes.NewReader(b))
	}
	var out bytes.Buffer
	if err := api.ImportImages(nil, &out, rs, pdfcpu.DefaultImportConfig(), model.NewDefaultConfiguration()); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "book.pdf")
	if err := os.WriteFile(p, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPDFCoverIsTheImageOnTheFirstPage(t *testing.T) {
	img, err := PDF(pdfOf(t, jpegBytes(t, 600, 900), jpegBytes(t, 800, 1200)))
	if err != nil {
		t.Fatal(err)
	}
	// The first page's image, not the larger one on page two.
	if b := img.Bounds(); b.Dx() != 600 || b.Dy() != 900 {
		t.Errorf("cover is %v, want the 600x900 first page", b)
	}
}

func TestPDFWithoutACoverSizedImageHasNone(t *testing.T) {
	for name, img := range map[string][]byte{
		"small logo":  jpegBytes(t, 120, 120),
		"wide banner": jpegBytes(t, 1200, 400),
	} {
		if _, err := PDF(pdfOf(t, img)); !errors.Is(err, ErrNoCover) {
			t.Errorf("%s: err = %v, want ErrNoCover", name, err)
		}
	}
}

func TestPDFThatIsNotAPDFIsAnErrorNotAPanic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "junk.pdf")
	os.WriteFile(p, []byte("%PDF-1.7\nthis is not a pdf at all\n%%EOF"), 0o644)
	if _, err := PDF(p); err == nil {
		t.Error("no error for a broken PDF")
	}
}
