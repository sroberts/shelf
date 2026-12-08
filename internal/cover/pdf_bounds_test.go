package cover

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sroberts/shelf/internal/cover/pdftest"
)

// Running out of memory is the one failure a scan cannot recover from: the
// process dies, stores nothing for the file, and under a supervisor restarts
// and scans the same file again. These files are each a few kilobytes and
// ask pdfcpu for hundreds of megabytes or more. Each must come back as no
// cover, having spent little.

// allocCeiling is what one file may make Thumbnail allocate, transient
// buffers included. Without the bounds these files ask for 128 MiB to
// several gigabytes.
const allocCeiling = 64 << 20

// zeros returns n zero bytes, zlib-compressed: a tiny stream that inflates
// to n bytes.
func zeros(t *testing.T, n int) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for n > 0 {
		k := min(n, len(chunk))
		if _, err := w.Write(chunk[:k]); err != nil {
			t.Fatal(err)
		}
		n -= k
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// hostile writes objs and checks that Thumbnail finds no cover, and how much
// it allocated doing so.
func hostile(t *testing.T, objs []pdftest.Object) {
	t.Helper()
	hostileBytes(t, pdftest.Assemble(objs))
}

// hostileBytes is hostile for a file pdftest.Assemble cannot describe.
func hostileBytes(t *testing.T, data []byte) {
	t.Helper()
	hostileWithin(t, data, allocCeiling)
}

// hostileWithin is hostileBytes with its own allocation ceiling, for files
// whose refusal is bounded but not small.
func hostileWithin(t *testing.T, data []byte, ceiling uint64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hostile.pdf")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := PDFThumbnail(path, 0)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrNoCover) {
		t.Errorf("err = %v, want ErrNoCover", err)
	}
	if spent := after.TotalAlloc - before.TotalAlloc; spent > ceiling {
		t.Errorf("allocated %d MiB looking for a cover, want under %d", spent>>20, ceiling>>20)
	}
}

func catalogAndPage(contents string, resources string) []pdftest.Object {
	return []pdftest.Object{
		{Dict: "<< /Type /Catalog /Pages 2 0 R >>"},
		{Dict: "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"},
		{Dict: "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 432 648] /Resources " + resources +
			" /Contents " + contents + " >>"},
	}
}

// One compressed stream of zeros listed many times as the page's content.
// pdfcpu's page reader would decode each copy and join them all.
func TestRepeatedContentStreamIsRefused(t *testing.T) {
	body := zeros(t, 2<<20) // 64 copies: 128 MiB asked of a 4 MiB budget
	contents := "[" + strings.Repeat("4 0 R ", 64) + "]"
	objs := append(catalogAndPage(contents, "<< >>"),
		pdftest.Object{Dict: fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>", len(body)), Data: body})
	hostile(t, objs)
}

// A stream that claims to be half a gigabyte long in a file of a few
// hundred bytes. pdfcpu sizes its buffer from the claim.
func TestStreamLongerThanTheFileIsRefused(t *testing.T) {
	objs := catalogAndPage("4 0 R", "<< >>")
	objs = append(objs, pdftest.Object{Dict: "<< /Length 500000000 >>", Data: []byte("q Q")})
	hostile(t, objs)
}

// Forms drawn on the page that together overrun the content budget. The
// page also draws a page-sized picture, so if the overrun were dropped the
// picture would become the cover of a page that was never read in full.
func TestFormsOverrunningTheBudgetMeanNoCover(t *testing.T) {
	form := zeros(t, 2<<20)
	pixels := zeros(t, 600*900*3)
	content := "q /F1 Do /F2 Do /F3 Do Q q 432 0 0 648 0 0 cm /Im1 Do Q"
	objs := catalogAndPage("4 0 R", "<< /XObject << /F1 5 0 R /F2 6 0 R /F3 7 0 R /Im1 8 0 R >> >>")
	objs = append(objs, pdftest.Object{Dict: fmt.Sprintf("<< /Length %d >>", len(content)), Data: []byte(content)})
	for i := 0; i < 3; i++ {
		objs = append(objs, pdftest.Object{Dict: fmt.Sprintf("<< /Type /XObject /Subtype /Form /BBox [0 0 1 1] "+
			"/Filter /FlateDecode /Length %d >>", len(form)), Data: form})
	}
	objs = append(objs, pdftest.Object{Dict: fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 600 /Height 900 "+
		"/ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>", len(pixels)), Data: pixels})
	hostile(t, objs)
}

// A page-sized image whose dictionary passes every check, but whose
// compressed stream inflates far past what its size could need.
func TestImageStreamThatInflatesPastItsSizeIsRefused(t *testing.T) {
	body := zeros(t, 16<<20) // three times what 600x900 could need
	objs := catalogAndPage("4 0 R", "<< /XObject << /Im1 5 0 R >> >>")
	content := "q 432 0 0 648 0 0 cm /Im1 Do Q"
	objs = append(objs,
		pdftest.Object{Dict: fmt.Sprintf("<< /Length %d >>", len(content)), Data: []byte(content)},
		pdftest.Object{Dict: fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 600 /Height 900 "+
			"/ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>", len(body)), Data: body})
	hostile(t, objs)
}

// The same through the soft mask, which pdfcpu fetches and decodes itself.
func TestSoftMaskThatInflatesPastItsSizeIsRefused(t *testing.T) {
	pixels := zeros(t, 600*900*3)
	mask := zeros(t, 16<<20)
	objs := catalogAndPage("4 0 R", "<< /XObject << /Im1 5 0 R >> >>")
	content := "q 432 0 0 648 0 0 cm /Im1 Do Q"
	objs = append(objs,
		pdftest.Object{Dict: fmt.Sprintf("<< /Length %d >>", len(content)), Data: []byte(content)},
		pdftest.Object{Dict: fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 600 /Height 900 "+
			"/ColorSpace /DeviceRGB /BitsPerComponent 8 /SMask 6 0 R /Filter /FlateDecode /Length %d >>", len(pixels)), Data: pixels},
		pdftest.Object{Dict: fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 600 /Height 900 "+
			"/ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>", len(mask)), Data: mask})
	hostile(t, objs)
}

// A flate image that is honest about its size still makes a cover: the
// bounds must not cost the PDFs they are there to protect.
func TestHonestFlateImageIsStillACover(t *testing.T) {
	pixels := zeros(t, 600*900*3)
	objs := catalogAndPage("4 0 R", "<< /XObject << /Im1 5 0 R >> >>")
	content := "q 432 0 0 648 0 0 cm /Im1 Do Q"
	objs = append(objs,
		pdftest.Object{Dict: fmt.Sprintf("<< /Length %d >>", len(content)), Data: []byte(content)},
		pdftest.Object{Dict: fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 600 /Height 900 "+
			"/ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>", len(pixels)), Data: pixels})
	path := filepath.Join(t.TempDir(), "honest.pdf")
	if err := os.WriteFile(path, pdftest.Assemble(objs), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PDFThumbnail(path, 0); err != nil {
		t.Errorf("an honest flate image got no cover: %v", err)
	}
}

// Saved states past the cap are counted, not stored, and Q still unwinds
// them in order: the render mode set inside comes back out.
func TestDeepSaveStackStaysInStep(t *testing.T) {
	content := strings.Repeat("q ", 300) + "BT 3 Tr ET " + strings.Repeat("Q ", 300) + "BT (x) Tj ET"
	if n := visibleTextOps([]byte(content)); n != 1 {
		t.Errorf("visible text = %d, want 1: Q did not restore the mode", n)
	}
	inside := strings.Repeat("q ", 300) + "BT 3 Tr (x) Tj ET"
	if n := visibleTextOps([]byte(inside)); n != 0 {
		t.Errorf("visible text = %d, want 0: still inside the invisible mode", n)
	}
}
