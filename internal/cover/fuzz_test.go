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
