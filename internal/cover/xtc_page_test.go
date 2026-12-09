package cover

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// xtcPages builds an XTC holding each page record in order, with a current
// (56-byte) header and the page table straight after it.
func xtcPages(pages ...[]byte) []byte {
	le := binary.LittleEndian
	tableOff := xtcHeaderSize
	buf := make([]byte, tableOff+pageEntrySize*len(pages))
	le.PutUint32(buf[0:], xtcMagic)
	buf[4] = 1
	le.PutUint16(buf[6:], uint16(len(pages)))
	le.PutUint64(buf[0x18:], uint64(tableOff))
	for i, p := range pages {
		le.PutUint64(buf[tableOff+i*pageEntrySize:], uint64(len(buf)))
		le.PutUint32(buf[tableOff+i*pageEntrySize+8:], uint32(len(p)))
		buf = append(buf, p...)
	}
	return buf
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "book.xtc")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestXTCPageReadsTheNthPage(t *testing.T) {
	white := pageRecord(xtgMagic, 8, 1, []byte{0xFF})
	black := pageRecord(xtgMagic, 8, 2, []byte{0x00, 0x00})
	p := writeTemp(t, xtcPages(white, black, white))

	n, err := XTCPageCount(p)
	if err != nil || n != 3 {
		t.Fatalf("XTCPageCount = %d, %v; want 3", n, err)
	}
	img, err := XTCPage(p, 1)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 8 || b.Dy() != 2 {
		t.Fatalf("page 1 bounds %v, want 8x2", b)
	}
	if g := gray(t, img, 0, 0); g != 0 {
		t.Errorf("page 1 pixel = %#x, want black", g)
	}
	// XTC keeps returning the first page.
	img, err = XTC(p)
	if err != nil {
		t.Fatal(err)
	}
	if g := gray(t, img, 0, 0); g != 0xFF || img.Bounds().Dy() != 1 {
		t.Errorf("XTC did not return the first page")
	}
}

func TestXTCPageOutOfRange(t *testing.T) {
	p := writeTemp(t, xtcPages(pageRecord(xtgMagic, 8, 1, []byte{0xFF})))
	for _, n := range []int{-1, 1, 1 << 20} {
		if _, err := XTCPage(p, n); !errors.Is(err, ErrPageOutOfRange) {
			t.Errorf("XTCPage(%d) = %v, want ErrPageOutOfRange", n, err)
		}
	}
}

func TestXTCPageCountClampedToTheTable(t *testing.T) {
	// The header claims 65535 pages, but the file has room for only a few
	// table entries. Trusting the header would read entries past the end.
	data := xtcPages(pageRecord(xtgMagic, 8, 1, []byte{0xFF}))
	binary.LittleEndian.PutUint16(data[6:], 0xFFFF)
	n, _, err := readXTCHeader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if max := (len(data) - xtcHeaderSize) / pageEntrySize; n > max {
		t.Errorf("count %d exceeds the %d entries the file can hold", n, max)
	}
	// The last "entry" is page bytes, not a real table entry.
	if _, err := readXTCPage(bytes.NewReader(data), int64(len(data)), n-1); err == nil {
		t.Error("an entry read out of page data decoded without error")
	}
}

func TestXTCWithNoPagesHasNoCover(t *testing.T) {
	p := writeTemp(t, xtcPages())
	if _, err := XTC(p); !errors.Is(err, ErrNoCover) {
		t.Errorf("XTC = %v, want ErrNoCover", err)
	}
	if n, err := XTCPageCount(p); err != nil || n != 0 {
		t.Errorf("XTCPageCount = %d, %v; want 0", n, err)
	}
}
