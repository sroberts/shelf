package cover

import (
	"bytes"
	"fmt"
	"image"
	"io"
	"math"
	"os"

	// Decoders for what pdfcpu hands back: DCT streams as JPEG, Flate as PNG,
	// CCITT and CMYK data as TIFF.
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/tiff"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"github.com/sroberts/shelf/internal/epub"
)

func init() {
	// pdfcpu otherwise reads, and creates, a config file under the user's
	// config directory, caching it in an unsynchronized global and panicking
	// on any problem with it. decant sets the same sentinel for the same
	// reasons; setting it here too keeps covers right in any binary or test
	// that does not happen to link decant.
	model.ConfigPath = "disable"
}

// Nothing here can render a page, so a cover has to be a picture already on
// the first page. It counts only when it is plausibly the whole page: big
// enough, and the same shape as the page it sits on. A full-page cover image
// or a scanned page matches its page; a logo, a photo in a letter or a banner
// does not. A PDF whose first page is typeset text has no cover to give.
//
// The page must be portrait too. A slide deck's first slide often is a
// full-page picture, but a landscape thumbnail in a book's portrait frame is
// cropped to a sliver of the middle, which reads worse than the stand-in.
const (
	minCoverSide = 300
	// shapeTolerance is how far the image's aspect ratio may stray from the
	// page's, as a fraction of the page's.
	shapeTolerance = 0.12
	// maxImageBytes bounds what one embedded image may read into memory.
	maxImageBytes = 64 << 20
	// formDepth is how deep to look into form XObjects, which some
	// producers wrap a page image in.
	formDepth = 2
)

// candidate is an image on the first page, measured from its dictionary.
type candidate struct {
	sd    *types.StreamDict
	name  string
	objNr int
	w, h  int
}

// PDF returns the picture that fills a PDF's first page, which in scanned
// books and most ebook PDFs is the cover.
func PDF(path string) (img image.Image, err error) {
	// pdfcpu reports some damage by panicking. A broken PDF has no cover; it
	// must not take the scan, or the server, down with it.
	defer func() {
		if r := recover(); r != nil {
			img, err = nil, fmt.Errorf("pdf: %v", r)
		}
	}()

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	// Read, not ReadValidateAndOptimize: validating and optimizing walks the
	// whole document, which took seconds on an ordinary PDF. Only the first
	// page's dictionary and its images are needed.
	ctx, err := api.ReadContext(f, conf)
	if err != nil {
		return nil, fmt.Errorf("pdf: %w", err)
	}
	// ReadContext leaves the page count unset. EnsurePageCount dereferences
	// the page tree root without checking it resolved, so check that first,
	// as decant does.
	if root, err := ctx.XRefTable.Pages(); err != nil || root == nil {
		return nil, fmt.Errorf("pdf: no page tree: %v", err)
	}
	if err := ctx.EnsurePageCount(); err != nil {
		return nil, fmt.Errorf("pdf: %w", err)
	}
	if ctx.PageCount < 1 {
		return nil, ErrNoCover
	}
	page, _, inherited, err := ctx.PageDict(1, false)
	if err != nil {
		return nil, fmt.Errorf("pdf: %w", err)
	}

	pageAspect, ok := aspectOf(page, inherited, ctx.XRefTable)
	if !ok || pageAspect < 1 {
		return nil, ErrNoCover
	}

	res, _ := ctx.DereferenceDict(page["Resources"])
	if res == nil && inherited != nil {
		res = inherited.Resources
	}
	var best *candidate
	for _, c := range images(ctx.XRefTable, res, formDepth) {
		if c.w < minCoverSide || c.h < minCoverSide {
			continue
		}
		if math.Abs(float64(c.h)/float64(c.w)-pageAspect) > shapeTolerance*pageAspect {
			continue
		}
		if best == nil || c.w*c.h > best.w*best.h {
			best = &c
		}
	}
	if best == nil {
		return nil, ErrNoCover
	}
	if int64(best.w)*int64(best.h) > epub.MaxImagePixels {
		return nil, fmt.Errorf("%w: %dx%d", epub.ErrImageTooLarge, best.w, best.h)
	}

	pi, err := pdfcpu.ExtractImage(ctx, best.sd, false, best.name, best.objNr, false)
	if err != nil {
		return nil, fmt.Errorf("pdf image: %w", err)
	}
	if pi == nil || pi.Reader == nil {
		return nil, ErrNoCover
	}
	data, err := io.ReadAll(io.LimitReader(pi, maxImageBytes))
	if err != nil {
		return nil, fmt.Errorf("pdf image: %w", err)
	}
	if err := epub.CheckImageSize(data); err != nil {
		return nil, err
	}
	img, _, err = image.Decode(bytes.NewReader(data))
	if err != nil {
		// JPEG 2000 and other filters Go cannot decode land here.
		return nil, fmt.Errorf("pdf image (%s, %dx%d): %w", pi.FileType, best.w, best.h, err)
	}
	return img, nil
}

// aspectOf is the page's height over width as displayed: its crop box, or
// media box, turned by its rotation.
func aspectOf(page types.Dict, inh *model.InheritedPageAttrs, xref *model.XRefTable) (float64, bool) {
	box := func(key string) *types.Rectangle {
		a, err := xref.DereferenceArray(page[key])
		if err != nil || len(a) != 4 {
			return nil
		}
		var v [4]float64
		for i, o := range a {
			n, err := xref.DereferenceNumber(o)
			if err != nil {
				return nil
			}
			v[i] = n
		}
		return types.NewRectangle(v[0], v[1], v[2], v[3])
	}
	r := box("CropBox")
	if r == nil {
		r = box("MediaBox")
	}
	rotate := 0
	if inh != nil {
		if r == nil {
			r = inh.CropBox
		}
		if r == nil {
			r = inh.MediaBox
		}
		rotate = inh.Rotate
	}
	if n, err := xref.DereferenceInteger(page["Rotate"]); err == nil && n != nil {
		rotate = n.Value()
	}
	if r == nil || r.Width() <= 0 || r.Height() <= 0 {
		return 0, false
	}
	aspect := r.Height() / r.Width()
	if ((rotate%360)+360)%180 == 90 {
		aspect = 1 / aspect
	}
	return aspect, true
}

// images lists the image XObjects in res, looking depth levels into forms.
func images(xref *model.XRefTable, res types.Dict, depth int) []candidate {
	if res == nil {
		return nil
	}
	xobjs, err := xref.DereferenceDict(res["XObject"])
	if err != nil || xobjs == nil {
		return nil
	}
	var out []candidate
	for name, o := range xobjs {
		sd, _, err := xref.DereferenceStreamDict(o)
		if err != nil || sd == nil {
			continue
		}
		switch sub := sd.Dict.Subtype(); {
		case sub != nil && *sub == "Image":
			if m := sd.Dict.BooleanEntry("ImageMask"); m != nil && *m {
				continue
			}
			w, h := sd.Dict.IntEntry("Width"), sd.Dict.IntEntry("Height")
			if w == nil || h == nil {
				continue
			}
			objNr := 0
			if ir, ok := o.(types.IndirectRef); ok {
				objNr = ir.ObjectNumber.Value()
			}
			out = append(out, candidate{sd: sd, name: name, objNr: objNr, w: *w, h: *h})
		case sub != nil && *sub == "Form" && depth > 0:
			inner, _ := xref.DereferenceDict(sd.Dict["Resources"])
			out = append(out, images(xref, inner, depth-1)...)
		}
	}
	return out
}
