package cover

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"github.com/sroberts/shelf/internal/cover/pdftest"
)

// These files attack pdfcpu's reading of the document, before any page is
// looked at. ReadContext parses every object the cross-reference names, at
// the offset it names, and keeps them all, so the cost of reading is set by
// what the xref claims rather than by what the file holds.

// xrefRow is one row of a cross-reference stream with /W [1 4 2].
type xrefRow struct {
	typ  byte
	f2   uint32
	f3   uint16
	same int // repeat the row this many times
}

// xrefStreamPDF writes bodies as objects numbered from 1, skipping empty
// ones, and indexes them with a cross-reference stream. inStm maps an object
// number to the object stream and index that hold it. extra rows follow the
// file's own, each naming an object number past the last.
func xrefStreamPDF(t *testing.T, bodies []string, inStm map[int][2]int, extra []xrefRow) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := map[int]int{}
	for i, o := range bodies {
		if o == "" {
			continue
		}
		offs[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xrefNr := len(bodies) + 1
	offs[xrefNr] = b.Len()
	var rows bytes.Buffer
	put := func(r xrefRow) {
		for range max(r.same, 1) {
			rows.WriteByte(r.typ)
			_ = binary.Write(&rows, binary.BigEndian, r.f2)
			_ = binary.Write(&rows, binary.BigEndian, r.f3)
		}
	}
	put(xrefRow{typ: 0, f3: 65535})
	for n := 1; n <= xrefNr; n++ {
		if c, ok := inStm[n]; ok {
			put(xrefRow{typ: 2, f2: uint32(c[0]), f3: uint16(c[1])})
		} else if off, ok := offs[n]; ok {
			put(xrefRow{typ: 1, f2: uint32(off)})
		} else {
			put(xrefRow{})
		}
	}
	size := xrefNr + 1
	for _, r := range extra {
		put(r)
		size += max(r.same, 1)
	}
	data := zlibBytes(t, rows.Bytes())
	fmt.Fprintf(&b, "%d 0 obj\n<< /Type /XRef /Size %d /W [1 4 2] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n",
		xrefNr, size, len(data))
	b.Write(data)
	b.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&b, "startxref\n%d\n%%%%EOF\n", offs[xrefNr])
	return b.Bytes()
}

// objStm is an object stream holding one object, body, numbered objNr,
// padded with pad bytes of whitespace that compress to almost nothing.
func objStm(t *testing.T, objNr int, body string, pad int) string {
	t.Helper()
	prolog := fmt.Sprintf("%d 0 ", objNr)
	content := prolog + body + " " + strings.Repeat(" ", pad)
	data := zlibBytes(t, []byte(content))
	return fmt.Sprintf("<< /Type /ObjStm /N 1 /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream",
		len(prolog), len(data), data)
}

var plainPage = []string{
	"<< /Type /Catalog /Pages 2 0 R >>",
	"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
	"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 432 648] /Contents 4 0 R >>",
	"<< /Length 3 >>\nstream\nq Q\nendstream",
}

// fileLength rewrites every 9999999 in data to data's own length.
func fileLength(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("9999999"), fmt.Appendf(nil, "%07d", len(data)))
}

// Thousands of small streams, each claiming to run to the end of the file.
// pdfcpu allocates a stream's declared length before reading it, and keeps
// the whole buffer when it finds endstream early: 230 KiB asked for 718 MiB.
func TestStreamsClaimingTheRestOfTheFileAreRefused(t *testing.T) {
	objs := catalogAndPage("4 0 R", "<< >>")
	objs = append(objs, pdftest.Object{Dict: "<< /Length 3 >>", Data: []byte("q Q")})
	for range 3000 {
		objs = append(objs, pdftest.Object{Dict: "<< /Length 9999999 >>", Data: []byte("x")})
	}
	hostileBytes(t, fileLength(pdftest.Assemble(objs)))
}

// One stream at the end of the file, named by twenty thousand xref entries.
// pdfcpu does not check that the object at an offset has the entry's number,
// so it reads the stream once per entry: 200 KiB asked for 4.3 GiB.
func TestXRefEntriesNamingOneStreamAreRefused(t *testing.T) {
	bodies := append(append([]string{}, plainPage...),
		"[ ("+strings.Repeat("x", 200<<10)+") ]",
		"<< /Length 9999999 >>\nstream\nx\nendstream")
	off := bytes.Index(xrefStreamPDF(t, bodies, nil, nil), []byte("6 0 obj"))
	data := xrefStreamPDF(t, bodies, nil, []xrefRow{{typ: 1, f2: uint32(off), same: 20000}})
	hostileBytes(t, fileLength(data))
}

// One dictionary named by tens of thousands of xref entries, each parsed and
// kept afresh: 7 KiB ran 18 seconds and allocated 13 GiB. The read allowance
// stops it after a few thousand copies, a fixed cost of a few hundred MiB.
func TestXRefEntriesNamingOneObjectAreRefused(t *testing.T) {
	var d strings.Builder
	d.WriteString("<< ")
	for i := range 600 {
		fmt.Fprintf(&d, "/a%d %d ", i, i)
	}
	d.WriteString(">>")
	bodies := append(append([]string{}, plainPage...), d.String())
	off := bytes.Index(xrefStreamPDF(t, bodies, nil, nil), []byte("5 0 obj"))
	hostileWithin(t, xrefStreamPDF(t, bodies, nil, []xrefRow{{typ: 1, f2: uint32(off), same: 99000}}), 512<<20)
}

// A million compressed entries, all naming one object. Each costs a table
// entry: 10 KiB asked for 200 MiB.
func TestXRefEntriesPastTheFilesSizeAreRefused(t *testing.T) {
	bodies := append(append([]string{}, plainPage...), objStm(t, 5, "<< /A 1 >>", 0))
	hostileBytes(t, xrefStreamPDF(t, bodies, nil, []xrefRow{{typ: 2, f2: 5, same: 999000}}))
}

// Object streams that each decode within a per-stream cap, but together
// keep far more than a cover is worth. Each holds the resources of a form
// the page draws, so the page walk decodes every one of them, and pdfcpu
// keeps each decoded stream for as long as the document is open.
func TestObjectStreamsOverrunningTheirBudgetAreRefused(t *testing.T) {
	const forms = 48
	var content, xobjs strings.Builder
	for i := range forms {
		fmt.Fprintf(&content, "/F%d Do ", i)
		fmt.Fprintf(&xobjs, "/F%d %d 0 R ", i, 6+i)
	}
	bodies := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 432 648] /Contents 4 0 R /Resources 5 0 R >>",
		stream("", []byte(content.String())),
		"<< /XObject << " + xobjs.String() + ">> >>",
	}
	// Objects 6.. are the forms, the object streams follow them, and the
	// resources they hold are numbered from 200, past both.
	const res = 200
	inStm := map[int][2]int{}
	for i := range forms {
		bodies = append(bodies, stream(fmt.Sprintf("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources %d 0 R", res+i), []byte("q Q")))
	}
	for i := range forms {
		bodies = append(bodies, objStm(t, res+i, "<< >>", 6<<20))
		inStm[res+i] = [2]int{len(bodies), 0}
	}
	for len(bodies) < res+forms {
		bodies = append(bodies, "") // free entries, overridden by inStm
	}
	// Without the budget this kept 1 GiB; the trial decodes cost a few times
	// the 32 MiB budget, since each grows its buffer by doubling: about
	// 150 MiB, and 180 MiB under the race detector, which CI runs. The
	// ceiling separates bounded from unbounded, not one bound from another.
	hostileWithin(t, xrefStreamPDF(t, bodies, inStm, nil), 256<<20)
}
