// Package pdftest writes minimal one-page PDFs for tests, so cover detection
// can be exercised without checking binary fixtures into the repository.
package pdftest

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"strings"
)

// Top and Bottom are the colours of the two halves of every image written,
// so a test can tell which way up a cover came out.
var (
	Top    = color.RGBA{R: 200, G: 30, B: 30, A: 255}
	Bottom = color.RGBA{R: 30, G: 30, B: 200, A: 255}
)

// Page describes the single page to write.
type Page struct {
	// Width and Height are the page size in points.
	Width, Height int
	// Rotate is the page's /Rotate.
	Rotate int
	// ImageWidth and ImageHeight size a JPEG drawn across the whole page,
	// its top half Top and its bottom half Bottom. Zero means no image.
	ImageWidth, ImageHeight int
	// HeaderWidth and HeaderHeight, when set, are written into the JPEG's
	// own header in place of its real size, while the image dictionary
	// keeps the real one: a file that disagrees with itself.
	HeaderWidth, HeaderHeight int
	// Undrawn, when set, sizes a second image that the resources list but
	// the page never draws.
	UndrawnWidth, UndrawnHeight int
	// InheritResources hangs the resources on the page tree rather than
	// the page, as some producers do for every page of a scan.
	InheritResources bool
	// Text, when set, is drawn over the page in render mode TextMode.
	Text     string
	TextMode int
}

// Write writes the page to path as a PDF.
func Write(path string, p Page) error {
	data, err := Bytes(p)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func twoTone(w, h int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		c := Top
		if y >= h/2 {
			c = Bottom
		}
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type stream struct {
	dict string
	data []byte
}

// Bytes returns the page as a PDF.
func Bytes(p Page) ([]byte, error) {
	if strings.ContainsAny(p.Text, "()\\") {
		return nil, fmt.Errorf("pdftest: text must not contain parentheses or backslashes")
	}

	// Objects 1-5 are fixed; images follow from 6.
	var images []stream
	xobjects := ""
	content := "q\n"
	if p.ImageWidth > 0 {
		data, err := twoTone(p.ImageWidth, p.ImageHeight)
		if err != nil {
			return nil, err
		}
		if p.HeaderWidth > 0 {
			if err := patchSize(data, p.HeaderWidth, p.HeaderHeight); err != nil {
				return nil, err
			}
		}
		images = append(images, stream{imageDict(p.ImageWidth, p.ImageHeight, len(data)), data})
		xobjects += fmt.Sprintf(" /Im1 %d 0 R", 5+len(images))
		content += fmt.Sprintf("%d 0 0 %d 0 0 cm /Im1 Do\n", p.Width, p.Height)
	}
	if p.UndrawnWidth > 0 {
		data, err := twoTone(p.UndrawnWidth, p.UndrawnHeight)
		if err != nil {
			return nil, err
		}
		images = append(images, stream{imageDict(p.UndrawnWidth, p.UndrawnHeight, len(data)), data})
		xobjects += fmt.Sprintf(" /Im2 %d 0 R", 5+len(images))
	}
	content += "Q\n"
	if p.Text != "" {
		content += fmt.Sprintf("BT /F1 24 Tf %d Tr 72 72 Td (%s) Tj ET\n", p.TextMode, p.Text)
	}

	resources := "<< /ProcSet [/PDF /Text /ImageC] /Font << /F1 5 0 R >>"
	if xobjects != "" {
		resources += " /XObject <<" + xobjects + " >>"
	}
	resources += " >>"

	pages := "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"
	page := fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Rotate %d /Resources %s /Contents 4 0 R >>",
		p.Width, p.Height, p.Rotate, resources)
	if p.InheritResources {
		pages = fmt.Sprintf("<< /Type /Pages /Kids [3 0 R] /Count 1 /Resources %s >>", resources)
		page = fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Rotate %d /Contents 4 0 R >>",
			p.Width, p.Height, p.Rotate)
	}

	objs := []stream{
		{dict: "<< /Type /Catalog /Pages 2 0 R >>"},
		{dict: pages},
		{dict: page},
		{dict: fmt.Sprintf("<< /Length %d >>", len(content)), data: []byte(content)},
		{dict: "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"},
	}
	objs = append(objs, images...)
	return assemble(objs), nil
}

// Object is one indirect object for Assemble: a dictionary, and the stream
// data that follows it when Data is not nil. The dictionary's /Length is the
// caller's to write, so a test can make it lie.
type Object struct {
	Dict string
	Data []byte
}

// Assemble writes objs as a PDF, numbered from 1, with object 1 as the
// catalog. It is for hostile files that Page cannot describe.
func Assemble(objs []Object) []byte {
	s := make([]stream, len(objs))
	for i, o := range objs {
		s[i] = stream{dict: o.Dict, data: o.Data}
	}
	return assemble(s)
}

func assemble(objs []stream) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objs))
	for i, o := range objs {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\n", i+1, o.dict)
		if o.data != nil {
			out.WriteString("stream\n")
			out.Write(o.data)
			out.WriteString("\nendstream\n")
		}
		out.WriteString("endobj\n")
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return out.Bytes()
}

func imageDict(w, h, length int) string {
	return fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d "+
		"/ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>", w, h, length)
}

// patchSize rewrites the frame size in a baseline JPEG's SOF0 segment.
func patchSize(data []byte, w, h int) error {
	for i := 0; i+8 < len(data); i++ {
		if data[i] == 0xFF && data[i+1] == 0xC0 {
			data[i+5], data[i+6] = byte(h>>8), byte(h)
			data[i+7], data[i+8] = byte(w>>8), byte(w)
			return nil
		}
	}
	return fmt.Errorf("pdftest: no SOF0 segment")
}
