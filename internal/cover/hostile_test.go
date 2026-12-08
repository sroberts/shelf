package cover

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func totalAlloc() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.TotalAlloc
}

// rawPDF assembles a PDF from numbered object bodies (object n is objs[n-1])
// with a correct cross-reference table, so a test can describe exactly the
// hostile structure it needs. Object 1 must be the catalog.
func rawPDF(t *testing.T, objs ...string) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	p := filepath.Join(t.TempDir(), "hostile.pdf")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func stream(dict string, data []byte) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

// drawAll is a content stream that draws each of xobjDict's n names. Only
// what a page draws can be its cover, so the walk follows Do, not the
// resource dictionary.
func drawAll(n int) []byte {
	var s strings.Builder
	for i := range n {
		fmt.Fprintf(&s, "/X%d Do ", i)
	}
	return []byte(s.String())
}

// drawn is a page content stream that draws the XObject named name across
// the page.
func drawn(name string) string {
	return stream("", []byte("q 600 0 0 900 0 0 cm /"+name+" Do Q"))
}

// xobjDict names the same object n times, which costs a few bytes a name.
func xobjDict(n, objNr int) string {
	var s strings.Builder
	s.WriteString("<< /XObject << ")
	for i := range n {
		fmt.Fprintf(&s, "/X%d %d 0 R ", i, objNr)
	}
	s.WriteString(">> >>")
	return s.String()
}

// Every name in a form's resources may point at one shared form, so a few
// kilobytes of names multiply into billions of visits two levels down. The
// walk must look at each object once, however often it is named.
func TestPDFFormFanOutIsBounded(t *testing.T) {
	const n = 400 // 400^3 = 64M candidates if names are followed blindly
	p := rawPDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 900] /Contents 7 0 R /Resources "+xobjDict(n, 4)+" >>",
		stream("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources "+xobjDict(n, 5), drawAll(n)),
		stream("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources "+xobjDict(n, 6), drawAll(n)),
		stream("/Type /XObject /Subtype /Image /Width 600 /Height 900 /ColorSpace /DeviceGray /BitsPerComponent 8", []byte{0}),
		stream("", drawAll(n)),
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		PDF(p)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("cover extraction is still walking a fanned-out form tree after 10s")
	}
}

func zlibBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w, _ := zlib.NewWriterLevel(&b, flate.BestCompression)
	w.Write(data)
	w.Close()
	return b.Bytes()
}

// An image stream may decompress to far more than its dimensions need. Twice
// deflated zeros reach gigabytes from a few hundred bytes (pdfcpu allows
// 512 MiB a stage); the
// decode must stop near what the declared image can use.
func TestPDFImageDecompressionBombIsRefused(t *testing.T) {
	inner := zlibBytes(t, make([]byte, 64<<20))
	outer := zlibBytes(t, inner)
	p := rawPDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 900] /Contents 5 0 R /Resources << /XObject << /Im 4 0 R >> >> >>",
		stream("/Type /XObject /Subtype /Image /Width 600 /Height 900 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter [/FlateDecode /FlateDecode]", outer),
		drawn("Im"),
	)
	before := totalAlloc()
	_, err := PDF(p)
	got := totalAlloc() - before
	t.Logf("allocated %d MiB", got>>20)
	if got > 32<<20 {
		t.Errorf("decoding a %d-byte stream allocated %d MiB (err %v)", len(outer), got>>20, err)
	}
	if err == nil {
		t.Error("a bomb decoded to a cover")
	}
}

// The ceiling must still let through an ordinary deflated image.
func TestPDFFlateImageWithinItsSizeDecodes(t *testing.T) {
	pix := make([]byte, 600*900)
	for i := range pix {
		pix[i] = byte(i)
	}
	p := rawPDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 900] /Contents 5 0 R /Resources << /XObject << /Im 4 0 R >> >> >>",
		stream("/Type /XObject /Subtype /Image /Width 600 /Height 900 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode", zlibBytes(t, pix)),
		drawn("Im"),
	)
	img, err := PDF(p)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 600 || b.Dy() != 900 {
		t.Errorf("cover is %v", b)
	}
}

// Dimensions whose product wraps to zero in 64 bits must not slip past the
// pixel limit, and a form that contains itself must not loop.
func TestPDFHostileDimensionsAndCycles(t *testing.T) {
	for name, objs := range map[string][]string{
		"wrapping dimensions": {
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 600] /Contents 5 0 R /Resources << /XObject << /Im 4 0 R >> >> >>",
			stream("/Type /XObject /Subtype /Image /Width 4294967296 /Height 4294967296 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode", zlibBytes(t, make([]byte, 1<<20))),
			drawn("Im"),
		},
		"self-containing form": {
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 900] /Contents 5 0 R /Resources << /XObject << /F 4 0 R >> >> >>",
			stream("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources << /XObject << /F 4 0 R >> >>", []byte("/F Do")),
			drawn("F"),
		},
	} {
		p := rawPDF(t, append([]string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		}, objs...)...)
		if _, err := PDF(p); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
