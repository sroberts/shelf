package cover

import (
	"bytes"
	"testing"
)

// FuzzXTC holds the decoder to its one promise about hostile input: an error,
// never a panic or a read outside the file. Under plain go test it runs only
// the seeds, so it is fast and deterministic.
func FuzzXTC(f *testing.F) {
	f.Add(xtcFile(xtcMagic, xtcHeaderSize, pageRecord(xtgMagic, 10, 2, []byte{0xBF, 0xC0, 0, 0})))
	f.Add(xtcFile(xtchMagic, xtcLegacyHeader, pageRecord(xthMagic, 2, 8, []byte{0x80, 0x80, 0xC0, 0})))
	f.Add([]byte("XTC\x00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		img, err := readXTC(bytes.NewReader(data), int64(len(data)))
		if err == nil && img.Bounds().Empty() {
			t.Fatal("an empty page decoded without error")
		}
	})
}

// FuzzXTCPage extends the same promise to every page index, including ones
// the header does not declare.
func FuzzXTCPage(f *testing.F) {
	white := pageRecord(xtgMagic, 8, 1, []byte{0xFF})
	f.Add(xtcPages(white, pageRecord(xthMagic, 2, 8, []byte{0x80, 0x80, 0xC0, 0})), 1)
	f.Add(xtcPages(white), 5)
	f.Add(xtcPages(white, white), -1)
	f.Fuzz(func(t *testing.T, data []byte, n int) {
		img, err := readXTCPage(bytes.NewReader(data), int64(len(data)), n)
		if err == nil && img.Bounds().Empty() {
			t.Fatal("an empty page decoded without error")
		}
	})
}
