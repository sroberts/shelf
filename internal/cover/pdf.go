package cover

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"time"

	// Decoders for what pdfcpu hands back: DCT streams as JPEG, Flate as PNG,
	// CCITT and CMYK data as TIFF.
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/tiff"

	"github.com/pdfcpu/pdfcpu/pkg/filter"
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
	// maxXObjects bounds how many XObjects the walk examines. A first page
	// has a handful; a file naming one shared form thousands of times at
	// each level would otherwise multiply into billions of visits.
	maxXObjects = 256
	// readTimeout bounds parsing the document. Cover extraction runs inside
	// an upload request, and one crafted file must not hold it for long.
	readTimeout = 30 * time.Second
)

// limits tightens pdfcpu's own resource limits, which are sized for a tool
// that edits whole documents, to what finding one cover needs. They bound
// what parsing may decompress (object and cross-reference streams) and what
// rendering an image may allocate.
func limits() model.ResourceLimits {
	l := model.DefaultResourceLimits()
	l.MaxDecodeBytes = maxImageBytes
	l.MaxImagePixels = epub.MaxImagePixels
	l.MaxImageBytes = 4 * epub.MaxImagePixels
	l.MaxObjectCount = 1_000_000
	l.MaxXRefEntries = 1_000_000
	return l
}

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
	conf.Limits = limits()
	// Read, not ReadValidateAndOptimize: validating and optimizing walks the
	// whole document, which took seconds on an ordinary PDF. Only the first
	// page's dictionary and its images are needed.
	rc, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	ctx, err := pdfcpu.ReadWithContext(rc, f, conf)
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
	tooLarge := false
	w := walk{xref: ctx.XRefTable, seen: map[int]bool{}}
	for _, c := range w.images(res, formDepth) {
		if c.w < minCoverSide || c.h < minCoverSide {
			continue
		}
		// Divided, not multiplied: the dimensions are the file's to choose,
		// and a product of two large ones wraps to something small.
		if int64(c.w) > epub.MaxImagePixels/int64(c.h) {
			tooLarge = true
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
		if tooLarge {
			return nil, epub.ErrImageTooLarge
		}
		return nil, ErrNoCover
	}
	if err := decodeBounded(ctx.XRefTable, best); err != nil {
		return nil, fmt.Errorf("pdf image: %w", err)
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

// decodeBounded decodes the image's stream with a ceiling taken from its
// declared dimensions. pdfcpu decodes up to 512 MiB a filter stage whatever
// the image needs, so a few hundred bytes of doubly deflated zeros otherwise
// allocate a gigabyte. ExtractImage reuses the decoded content.
func decodeBounded(xref *model.XRefTable, c *candidate) error {
	sd := c.sd
	if len(sd.FilterPipeline) == 0 {
		return nil // stored raw: bounded by the file
	}
	// Components default to the most a common colour space has; CCITT and
	// some damaged images name none.
	comp := 4
	if n, err := pdfcpu.ColorSpaceComponents(xref, sd); err == nil && n > 0 {
		comp = n
	}
	bpc := 8
	if p := sd.Dict.IntEntry("BitsPerComponent"); p != nil {
		bpc = *p
	}
	if bpc < 1 || bpc > 16 || comp > 32 {
		return fmt.Errorf("%dx%d image has %d components of %d bits", c.w, c.h, comp, bpc)
	}
	// w*h is at most epub.MaxImagePixels here, so this cannot overflow.
	need := (int64(c.w)*int64(comp)*int64(bpc) + 7) / 8 * int64(c.h)
	// Headroom for filters whose output is not exactly the pixels, such as a
	// JPEG at maximum quality passed through undecoded.
	limit := min(need+need/4+1<<20, maxImageBytes)
	if last := sd.FilterPipeline[len(sd.FilterPipeline)-1]; last.Name == filter.DCT {
		// As pdfcpu's own decodeImage does: a four-component JPEG is the
		// one case its DCT stage decodes rather than passes through.
		sd.CSComponents = comp
	}
	return sd.DecodeWithLimit(limit)
}

// walk lists the image XObjects on a page, visiting each object once.
type walk struct {
	xref  *model.XRefTable
	seen  map[int]bool
	count int
}

// images lists the image XObjects in res, looking depth levels into forms.
func (w *walk) images(res types.Dict, depth int) []candidate {
	if res == nil {
		return nil
	}
	xref := w.xref
	xobjs, err := xref.DereferenceDict(res["XObject"])
	if err != nil || xobjs == nil {
		return nil
	}
	var out []candidate
	for name, o := range xobjs {
		if w.count >= maxXObjects {
			break
		}
		w.count++
		// A name repeated, or a form that contains itself, points at an
		// object already looked at. Direct objects have no number and cannot
		// be shared, so they need no record.
		if ir, ok := o.(types.IndirectRef); ok {
			nr := ir.ObjectNumber.Value()
			if w.seen[nr] {
				continue
			}
			w.seen[nr] = true
		}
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
			out = append(out, w.images(inner, depth-1)...)
		}
	}
	return out
}
