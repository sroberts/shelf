// Package pdfcover finds a cover for a PDF without rendering one.
//
// shelf has no PDF rasterizer, and adding one is a dependency it does not
// want. Most PDFs that look like books do not need one: a scanned book is a
// stack of page-sized images, and an ebook exported to PDF usually draws its
// cover as a single full-page picture. Both put an image on page 1 shaped
// like the page itself, and that image is the cover. A text-layer PDF whose
// first page is typeset text has no such image, and gets no cover rather
// than a thumbnail of a logo or a figure.
//
// pdfcpu is already compiled in through decant, so this costs no new module.
package pdfcover

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // pdfcpu passes DCT streams through as JPEG
	_ "image/png"  // and rasters most other images to PNG
	"io"
	"math"
	"os"

	// hhrutter/tiff rather than x/image/tiff: pdfcpu renders some CMYK
	// images to TIFF and the upstream decoder rejects that colour model.
	_ "github.com/hhrutter/tiff"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	pdfcpu "github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"github.com/sroberts/shelf/internal/epub"
)

// ErrNoCover means the PDF has no image on page 1 that could be its cover.
// It is the normal answer for a typeset document, not a failure.
var ErrNoCover = errors.New("pdf has no cover image")

const (
	// aspectTolerance is how far an image's shape may stray from the page's
	// and still count as covering it. Scans are cropped a little unevenly and
	// covers are often drawn with a thin margin; a figure is rarely within
	// 15% of the page's proportions and large as well.
	aspectTolerance = 0.15

	// minCoverSide rejects icons and logos that happen to be page-shaped.
	minCoverSide = 150

	// maxCoverBytes caps the encoded bytes read for one image.
	maxCoverBytes = 64 << 20
)

func init() {
	// Keep pdfcpu away from $XDG_CONFIG_HOME/pdfcpu/config.yml, for the
	// reasons decant gives: it is read into an unsynchronized global, a bad
	// file panics, and behaviour would depend on a file outside the library.
	// decant sets the same value; this package must not rely on decant's
	// init having run.
	model.ConfigPath = "disable"
}

// Thumbnail returns the cover of the PDF at path as a JPEG thumbnail of the
// given width, or ErrNoCover when page 1 carries no page-shaped image.
func Thumbnail(path string, width int) ([]byte, error) {
	img, err := Image(path)
	if err != nil {
		return nil, err
	}
	return epub.ThumbnailJPEG(img, width)
}

// Image returns the decoded cover image of the PDF at path.
func Image(path string) (img image.Image, err error) {
	// pdfcpu panics on some malformed input rather than returning an error.
	// A scan of ten thousand books must not die on one of them.
	defer func() {
		if r := recover(); r != nil {
			img, err = nil, fmt.Errorf("%w: pdf parser panic: %v", ErrNoCover, r)
		}
	}()

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	ctx, err := api.ReadContext(f, conf)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoCover, err)
	}
	if ctx.XRefTable.Encrypt != nil {
		// Encrypted streams would need a password to decode.
		return nil, fmt.Errorf("%w: pdf is encrypted", ErrNoCover)
	}
	if err := ctx.EnsurePageCount(); err != nil || ctx.PageCount < 1 {
		return nil, fmt.Errorf("%w: no pages", ErrNoCover)
	}

	page, _, attrs, err := ctx.PageDict(1, false)
	if err != nil || page == nil || attrs == nil {
		return nil, fmt.Errorf("%w: cannot read page 1", ErrNoCover)
	}
	pageW, pageH, ok := pageSize(attrs)
	if !ok {
		return nil, fmt.Errorf("%w: page 1 has no size", ErrNoCover)
	}

	// A page that sets visible text is a typeset page, or text laid over a
	// background, and either way its pictures are not a cover. Scans are
	// spared by visibleTextOps, which skips the invisible OCR layer.
	content, err := ctx.PageContent(page, 1)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read page 1 content", ErrNoCover)
	}
	imgs, text := scanPage(ctx.XRefTable, content, attrs.Resources)
	if text > 0 {
		return nil, fmt.Errorf("%w: page 1 sets text", ErrNoCover)
	}

	best, bestObj := (*types.StreamDict)(nil), 0
	bestArea := 0
	for _, c := range imgs {
		w, h := c.width, c.height
		if w < minCoverSide || h < minCoverSide || w*h > epub.MaxImagePixels {
			continue
		}
		if !sameShape(float64(w)/float64(h), pageW/pageH) {
			continue
		}
		if w*h > bestArea {
			best, bestObj, bestArea = c.sd, c.objNr, w*h
		}
	}
	if best == nil {
		return nil, ErrNoCover
	}

	// ExtractImage rather than RenderImage: it prepares the filter pipeline
	// RenderImage assumes has already run (decant found this the hard way).
	extracted, err := pdfcpu.ExtractImage(ctx, best, false, "", bestObj, false)
	if err != nil || extracted == nil || extracted.Reader == nil {
		return nil, fmt.Errorf("%w: page 1 image will not extract", ErrNoCover)
	}
	switch extracted.FileType {
	case "jpg", "png", "tif":
	default:
		// JPEG 2000 and JBIG2 have no pure-Go decoder.
		return nil, fmt.Errorf("%w: page 1 image is %s", ErrNoCover, extracted.FileType)
	}
	data, err := io.ReadAll(io.LimitReader(extracted.Reader, maxCoverBytes))
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("%w: page 1 image is empty", ErrNoCover)
	}
	img, _, err = image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: decode page 1 image: %v", ErrNoCover, err)
	}
	return img, nil
}

type candidate struct {
	sd            *types.StreamDict
	objNr         int
	width, height int
}

// maxFormDepth is how far scanPage looks into nested form XObjects. Some
// producers wrap a full-page picture in a form, and some wrap that form again.
const maxFormDepth = 2

// maxFormBytes caps how much of one form's content stream is decoded to look
// for text. A cover's forms are small; anything larger is not worth reading.
const maxFormBytes = 4 << 20

// scanPage lists the image XObjects page 1 draws and counts the visible text
// it draws, looking into form XObjects as far as maxFormDepth. Text inside a
// form counts: a slide deck's title over a background picture is often
// drawn from a form, and that picture is not a cover.
func scanPage(xt *model.XRefTable, content []byte, res types.Dict) (imgs []candidate, text int) {
	text = visibleTextOps(content)
	seen := map[int]bool{}
	var walk func(res types.Dict, depth int)
	walk = func(res types.Dict, depth int) {
		if res == nil {
			return
		}
		xobjs, err := xt.DereferenceDict(res["XObject"])
		if err != nil || xobjs == nil {
			return
		}
		for _, o := range xobjs {
			ref, ok := o.(types.IndirectRef)
			if !ok || seen[ref.ObjectNumber.Value()] {
				continue
			}
			seen[ref.ObjectNumber.Value()] = true
			sd, _, err := xt.DereferenceStreamDict(ref)
			if err != nil || sd == nil {
				continue
			}
			switch name(sd.Dict, "Subtype") {
			case "Image":
				// Width and Height may be indirect objects, so dereference
				// rather than reading the dictionary entry as it stands.
				w, h := dimension(xt, sd.Dict, "Width"), dimension(xt, sd.Dict, "Height")
				if w <= 0 || h <= 0 {
					continue
				}
				imgs = append(imgs, candidate{sd: sd, objNr: ref.ObjectNumber.Value(), width: w, height: h})
			case "Form":
				if depth >= maxFormDepth {
					continue
				}
				if err := sd.DecodeWithLimit(maxFormBytes); err == nil {
					text += visibleTextOps(sd.Content)
				}
				inner, _ := xt.DereferenceDict(sd.Dict["Resources"])
				walk(inner, depth+1)
			}
		}
	}
	walk(res, 0)
	return imgs, text
}

// pageSize returns the visible page size, turned for /Rotate, since a scan
// of a portrait page stored landscape and rotated is still portrait.
func pageSize(a *model.InheritedPageAttrs) (w, h float64, ok bool) {
	box := a.CropBox
	if box == nil {
		box = a.MediaBox
	}
	if box == nil {
		return 0, 0, false
	}
	w, h = math.Abs(box.Width()), math.Abs(box.Height())
	if w == 0 || h == 0 {
		return 0, 0, false
	}
	if r := ((a.Rotate % 360) + 360) % 360; r == 90 || r == 270 {
		w, h = h, w
	}
	return w, h, true
}

// sameShape reports whether two aspect ratios agree within aspectTolerance.
func sameShape(a, b float64) bool {
	return math.Abs(a-b)/b <= aspectTolerance
}

func dimension(xt *model.XRefTable, d types.Dict, key string) int {
	v, err := xt.DereferenceInteger(d[key])
	if err != nil || v == nil {
		return 0
	}
	return v.Value()
}

func name(d types.Dict, key string) string {
	if n := d.NameEntry(key); n != nil {
		return *n
	}
	return ""
}
