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

// Page describes the single page to write.
type Page struct {
	// Width and Height are the page size in points.
	Width, Height int
	// ImageWidth and ImageHeight size a solid-colour JPEG drawn across the
	// whole page. Zero means no image.
	ImageWidth, ImageHeight int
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

// Bytes returns the page as a PDF.
func Bytes(p Page) ([]byte, error) {
	var objs []string
	var imgObj []byte

	content := "q\n"
	resources := "<< /ProcSet [/PDF /Text /ImageC] /Font << /F1 5 0 R >>"
	if p.ImageWidth > 0 {
		img := image.NewRGBA(image.Rect(0, 0, p.ImageWidth, p.ImageHeight))
		for y := 0; y < p.ImageHeight; y++ {
			for x := 0; x < p.ImageWidth; x++ {
				img.Set(x, y, color.RGBA{R: 30, G: 90, B: 160, A: 255})
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, nil); err != nil {
			return nil, err
		}
		imgObj = buf.Bytes()
		resources += " /XObject << /Im1 6 0 R >>"
		content += fmt.Sprintf("%d 0 0 %d 0 0 cm /Im1 Do\n", p.Width, p.Height)
	}
	resources += " >>"
	content += "Q\n"
	if p.Text != "" {
		content += fmt.Sprintf("BT /F1 24 Tf %d Tr 72 72 Td (%s) Tj ET\n", p.TextMode, p.Text)
	}

	objs = append(objs,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources %s /Contents 4 0 R >>",
			p.Width, p.Height, resources),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	)

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, o := range objs {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	n := len(objs)
	if imgObj != nil {
		offsets = append(offsets, out.Len())
		n++
		fmt.Fprintf(&out, "%d 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d "+
			"/ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n",
			n, p.ImageWidth, p.ImageHeight, len(imgObj))
		out.Write(imgObj)
		out.WriteString("\nendstream\nendobj\n")
	}

	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", n+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", n+1, xref)
	if strings.Contains(p.Text, ")") {
		return nil, fmt.Errorf("pdftest: text must not contain a parenthesis")
	}
	return out.Bytes(), nil
}
