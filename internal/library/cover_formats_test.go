package library

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// writeCoverPDF writes a PDF whose only page is a 600x900 picture.
func writeCoverPDF(t *testing.T, p string) {
	t.Helper()
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewGray(image.Rect(0, 0, 600, 900)), nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := api.ImportImages(nil, &out, []io.Reader{&img}, pdfcpu.DefaultImportConfig(), model.NewDefaultConfiguration()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeXTC writes a one-page 1-bit XTC of 16x24 pixels, all white.
func writeXTC(t *testing.T, p string) {
	t.Helper()
	le := binary.LittleEndian
	const w, h = 16, 24
	data := bytes.Repeat([]byte{0xFF}, w/8*h)
	buf := make([]byte, 56+16+22)
	copy(buf, "XTC\x00")
	buf[4] = 1
	le.PutUint16(buf[6:], 1)
	le.PutUint64(buf[0x18:], 56)
	le.PutUint64(buf[56:], 72)
	le.PutUint32(buf[64:], uint32(22+len(data)))
	copy(buf[72:], "XTG\x00")
	le.PutUint16(buf[76:], w)
	le.PutUint16(buf[78:], h)
	le.PutUint32(buf[82:], uint32(len(data)))
	if err := os.WriteFile(p, append(buf, data...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanStoresCoversForPDFAndXTC(t *testing.T) {
	root := t.TempDir()
	pdf := filepath.Join(root, "scan.pdf")
	writeCoverPDF(t, pdf)
	xtc := filepath.Join(root, "page.xtc")
	writeXTC(t, xtc)
	txt := filepath.Join(root, "notes.txt")
	os.WriteFile(txt, []byte("plain text"), 0o644)

	db := openTestDB(t)
	if _, err := db.Scan(context.Background(), root, ScanOptions{NoCovers: true}); err != nil {
		t.Fatal(err)
	}
	// Indexed before covers: the next scan fills them in, as it does EPUBs.
	res, err := db.Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Covers != 2 {
		t.Errorf("backfill filled %d covers, want the PDF's and the XTC's", res.Covers)
	}
	for _, p := range []string{pdf, xtc} {
		b, err := db.ByPath(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := jpeg.Decode(bytes.NewReader(b.Cover)); err != nil {
			t.Errorf("%s: cover is not a JPEG thumbnail: %v", filepath.Base(p), err)
		}
	}
	if b, _ := db.ByPath(txt); b.Cover != nil {
		t.Error("a TXT got a cover")
	}

	// A fresh index extracts them on first sight.
	db2 := openTestDB(t)
	if _, err := db2.Scan(context.Background(), root, ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{pdf, xtc} {
		if b, _ := db2.ByPath(p); len(b.Cover) == 0 {
			t.Errorf("%s: no cover on a first scan", filepath.Base(p))
		}
	}
}
