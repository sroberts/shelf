// Package cover finds a cover image in the formats that do not declare one:
// the first page of an XTC, the way the reader's firmware does, and the
// picture on the first page of a PDF. EPUB covers are the epub package's.
package cover

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
)

// ErrNoCover is a file with nothing usable as a cover. It is normal, not a
// failure: the book keeps its typeset stand-in.
var ErrNoCover = errors.New("cover: none found")

// The XTC layout below is read off the CrossPoint firmware's own parser
// (lib/Xtc/Xtc/XtcTypes.h and XtcParser.cpp), not a published spec, and is
// limited to what the firmware itself reads to draw a page: the header, that
// page's table entry, and its bitmap. Where shelf's checks differ
// from the firmware's, they are stricter.
const (
	xtcMagic  = 0x00435458 // "XTC\0": 1-bit pages
	xtchMagic = 0x48435458 // "XTCH": 2-bit pages
	xtgMagic  = 0x00475458 // "XTG\0": a 1-bit page
	xthMagic  = 0x00485458 // "XTH\0": a 2-bit page

	xtcHeaderSize   = 56
	xtcLegacyHeader = 0x30 // older files start the page table here
	pageEntrySize   = 16
	pageHeaderSize  = 22

	// maxPageSide bounds a page's dimensions. The X4's panel is 480x800 and
	// no converter writes pages much larger; a header claiming more is
	// damaged or hostile, and decoding it would allocate without limit.
	maxPageSide = 4096
)

// ErrPageOutOfRange is a page number the file does not have.
var ErrPageOutOfRange = errors.New("cover: xtc page out of range")

// XTC returns the first page of an XTC or XTCH file as a grayscale image.
// The firmware uses the same page as the book's cover on its sleep screen and
// Continue Reading card.
func XTC(path string) (image.Image, error) {
	img, err := XTCPage(path, 0)
	if errors.Is(err, ErrPageOutOfRange) {
		// A file with no pages has no cover; callers treat that as normal.
		return nil, ErrNoCover
	}
	return img, err
}

// XTCPageCount reports how many pages an XTC or XTCH file declares.
func XTCPageCount(path string) (int, error) {
	f, size, err := openSized(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, _, err := readXTCHeader(f, size)
	return n, err
}

// XTCPage returns page n (0-based) of an XTC or XTCH file as a grayscale
// image. A page past the declared count is ErrPageOutOfRange.
func XTCPage(path string, n int) (image.Image, error) {
	f, size, err := openSized(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readXTCPage(f, size, n)
}

func openSized(path string) (*os.File, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, fi.Size(), nil
}

// readXTC decodes the first page, the cover.
func readXTC(r io.ReaderAt, size int64) (image.Image, error) {
	img, err := readXTCPage(r, size, 0)
	if errors.Is(err, ErrPageOutOfRange) {
		return nil, ErrNoCover
	}
	return img, err
}

// readXTCHeader validates the container header and returns the page count
// and the page table's offset. The count is clamped to the entries the file
// can actually hold, so a header claiming 65535 pages over a short table
// cannot send a caller reading past the end.
func readXTCHeader(r io.ReaderAt, size int64) (count int, tableOff int64, err error) {
	var hdr [xtcHeaderSize]byte
	if _, err := r.ReadAt(hdr[:], 0); err != nil {
		return 0, 0, fmt.Errorf("xtc header: %w", err)
	}
	le := binary.LittleEndian
	magic := le.Uint32(hdr[0:])
	if magic != xtcMagic && magic != xtchMagic {
		return 0, 0, fmt.Errorf("xtc: not an XTC file (magic %#08x)", magic)
	}
	count = int(le.Uint16(hdr[6:]))
	if count == 0 {
		return 0, 0, nil
	}
	tableOff = int64(le.Uint64(hdr[0x18:]))
	if tableOff < xtcLegacyHeader || tableOff > size-pageEntrySize {
		return 0, 0, fmt.Errorf("xtc: page table at %d is outside the file", tableOff)
	}
	if fit := (size - tableOff) / pageEntrySize; int64(count) > fit {
		count = int(fit)
	}
	return count, tableOff, nil
}

func readXTCPage(r io.ReaderAt, size int64, n int) (image.Image, error) {
	count, tableOff, err := readXTCHeader(r, size)
	if err != nil {
		return nil, err
	}
	if n < 0 || n >= count {
		return nil, fmt.Errorf("%w: page %d of %d", ErrPageOutOfRange, n, count)
	}
	le := binary.LittleEndian

	var entry [pageEntrySize]byte
	if _, err := r.ReadAt(entry[:], tableOff+int64(n)*pageEntrySize); err != nil {
		return nil, fmt.Errorf("xtc page table: %w", err)
	}
	pageOff := int64(le.Uint64(entry[0:]))
	if pageOff < 0 || pageOff > size-pageHeaderSize {
		return nil, fmt.Errorf("xtc: page %d at %d is outside the file", n, pageOff)
	}

	var ph [pageHeaderSize]byte
	if _, err := r.ReadAt(ph[:], pageOff); err != nil {
		return nil, fmt.Errorf("xtc page header: %w", err)
	}
	// The page decides the bit depth, not the container: the firmware notes
	// that some converters wrap 2-bit pages in a 1-bit header and the reverse.
	pageMagic := le.Uint32(ph[0:])
	w, h := int(le.Uint16(ph[4:])), int(le.Uint16(ph[6:]))
	if w == 0 || h == 0 || w > maxPageSide || h > maxPageSide {
		return nil, fmt.Errorf("xtc: page %d is %dx%d", n, w, h)
	}
	var want int
	switch pageMagic {
	case xtgMagic:
		want = (w + 7) / 8 * h
	case xthMagic:
		want = w * ((h + 7) / 8) * 2
	default:
		return nil, fmt.Errorf("xtc: page %d has unknown magic %#08x", n, pageMagic)
	}
	if got := int(le.Uint32(ph[0x0A:])); got != want {
		return nil, fmt.Errorf("xtc: page %d declares %d bytes, a %dx%d page is %d", n, got, w, h, want)
	}
	if pageOff+pageHeaderSize+int64(want) > size {
		return nil, fmt.Errorf("xtc: page %d runs past the end of the file", n)
	}
	data := make([]byte, want)
	if _, err := r.ReadAt(data, pageOff+pageHeaderSize); err != nil {
		return nil, fmt.Errorf("xtc page: %w", err)
	}

	img := image.NewGray(image.Rect(0, 0, w, h))
	if pageMagic == xtgMagic {
		// Row-major, 8 pixels a byte, most significant bit leftmost;
		// 1 is white.
		stride := (w + 7) / 8
		for y := range h {
			for x := range w {
				if data[y*stride+x/8]>>(7-x%8)&1 == 1 {
					img.SetGray(x, y, color.Gray{Y: 0xFF})
				}
			}
		}
		return img, nil
	}
	// Two bit planes, each column-major with columns stored right to left,
	// 8 vertical pixels a byte with the most significant bit topmost. A
	// pixel is (plane1 bit << 1) | plane2 bit, and the values are not in
	// order of darkness: 0 white, 1 dark grey, 2 light grey, 3 black.
	levels := [4]uint8{0xFF, 0x55, 0xAA, 0x00}
	colBytes := (h + 7) / 8
	plane := w * colBytes
	for x := range w {
		col := (w - 1 - x) * colBytes
		for y := range h {
			i, bit := col+y/8, 7-y%8
			v := (data[i]>>bit&1)<<1 | data[plane+i]>>bit&1
			img.SetGray(x, y, color.Gray{Y: levels[v]})
		}
	}
	return img, nil
}
