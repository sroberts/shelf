// A PDF's cover, found without rendering one.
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

package cover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // pdfcpu passes DCT streams through as JPEG
	_ "image/png"  // and rasters most other images to PNG
	"io"
	"math"
	"os"
	"time"

	// pdfcpu renders CCITT and CMYK images to TIFF.
	_ "golang.org/x/image/tiff"

	"github.com/pdfcpu/pdfcpu/pkg/filter"
	pdfcpu "github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"github.com/sroberts/shelf/internal/epub"
)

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

	// contentBudget is how many decoded bytes of content stream, page and
	// forms together, one PDF may cost. pdfcpu's own page-content reader
	// decodes each stream up to 512 MiB and joins them with no total, so a
	// small file listing one compressed stream many times asks for
	// gigabytes. A cover page draws a picture and little else, so a page
	// that overruns this is not a cover whatever it holds.
	contentBudget = 4 << 20

	// maxLookupBytes caps an indexed colour space's lookup table, which
	// holds at most 256 entries of a few bytes each.
	maxLookupBytes = 64 << 10

	// readTimeout bounds parsing the document. Cover extraction runs inside
	// an upload request, and one crafted file must not hold it for long.
	readTimeout = 30 * time.Second
)

// errBudget is returned when a PDF's content asks for more than the budget.
var errBudget = errors.New("content stream budget spent")

// errReadBudget is returned when reading a PDF asks for more than its size
// can justify.
var errReadBudget = errors.New("pdf read budget spent")

const (
	// maxObjStmBytes caps one object stream's decoded size.
	maxObjStmBytes = 8 << 20

	// objStmBudget caps all of a PDF's object streams decoded together.
	// pdfcpu decodes each on first use and keeps it, so a few kilobytes of
	// compressed object streams, each holding one object the page walk
	// reads, would otherwise keep hundreds of megabytes each.
	objStmBudget = 32 << 20
)

// readAllowance is how many bytes pdfcpu may ask to read from a file of
// size bytes. Every object is read through a fresh 4 KiB buffer and every
// stream into one of its declared length, so an honest file costs its size
// plus a few kilobytes an object. Past this, the file is naming the same
// bytes over and over.
func readAllowance(size int64) int64 {
	return 32<<20 + 8*size
}

// objectAllowance is how many objects a file of size bytes may declare.
func objectAllowance(size int64) int {
	return int(min(max(size/2, 100_000), 1_000_000))
}

// meteredFile counts the bytes pdfcpu asks to read, by the size of the
// buffer it reads into rather than what comes back: pdfcpu allocates a
// stream's declared length before reading it, so a stream at the end of the
// file that claims the file's whole length costs that much while yielding a
// few bytes. Spent, it fails every read and cancels the parse, whose loops
// check the context between objects.
type meteredFile struct {
	rs     io.ReadSeeker
	left   int64
	cancel context.CancelFunc
}

func (m *meteredFile) Read(p []byte) (int, error) {
	m.left -= int64(len(p))
	if m.left < 0 {
		m.cancel()
		return 0, errReadBudget
	}
	return m.rs.Read(p)
}

func (m *meteredFile) Seek(offset int64, whence int) (int64, error) {
	return m.rs.Seek(offset, whence)
}

// checkObjectStreams decodes a copy of every object stream within one
// shared limit, and fails if together they overrun it. pdfcpu keeps each
// object stream's decoded bytes once any object in it is read, with no
// total, so this has to be settled before the page walk reads anything.
func checkObjectStreams(xt *model.XRefTable, limit int64) error {
	for _, e := range xt.Table {
		if e == nil {
			continue
		}
		osd, ok := e.Object.(types.ObjectStreamDict)
		if !ok {
			continue
		}
		if limit <= 0 {
			return errBudget
		}
		// A copy: the table's own entry keeps its content undecoded, and
		// this trial's bytes are garbage as soon as it returns.
		sd := osd.StreamDict
		sd.Content = nil
		if err := sd.DecodeWithLimit(min(limit, maxObjStmBytes)); err != nil {
			return err
		}
		limit -= int64(len(sd.Content))
	}
	return nil
}

// budget is the decoded bytes a PDF has left to spend on content streams.
type budget struct{ left int64 }

// decode decodes sd's content within both the budget and perStream bytes.
func (b *budget) decode(sd *types.StreamDict, perStream int64) error {
	limit := min(b.left, perStream)
	if limit <= 0 {
		// Never pass pdfcpu a limit of 0: it means its 512 MiB default.
		return errBudget
	}
	if err := sd.DecodeWithLimit(limit); err != nil {
		return err
	}
	b.left -= int64(len(sd.Content))
	return nil
}

func init() {
	// Keep pdfcpu away from $XDG_CONFIG_HOME/pdfcpu/config.yml, for the
	// reasons decant gives: it is read into an unsynchronized global, a bad
	// file panics, and behaviour would depend on a file outside the library.
	// decant sets the same value; this package must not rely on decant's
	// init having run.
	model.ConfigPath = "disable"
}

// PDFThumbnail returns the cover of the PDF at path as a JPEG thumbnail of
// the given width, or ErrNoCover when page 1 carries no page-shaped image.
// It scales before turning a rotated page, which PDF cannot: turning goes
// pixel by pixel, and a scan can be tens of megapixels.
func PDFThumbnail(path string, width int) ([]byte, error) {
	img, rotate, err := coverImage(path)
	if err != nil {
		return nil, err
	}
	if width <= 0 {
		width = epub.DefaultThumbnailWidth
	}
	// Scale before turning: turning goes pixel by pixel, and a scan can be
	// tens of megapixels. A page turned a quarter is scaled to the height
	// that becomes the thumbnail's width.
	if rotate == 90 || rotate == 270 {
		b := img.Bounds()
		// Round up: the scaler truncates the height it computes, and
		// rounding down here would leave the thumbnail a pixel narrow.
		img = turn(epub.Thumbnail(img, (width*b.Dx()+b.Dy()-1)/b.Dy()), rotate)
	} else {
		img = turn(epub.Thumbnail(img, width), rotate)
	}
	return epub.ThumbnailJPEG(img, width)
}

// PDF returns the decoded cover image of the PDF at path, turned the way a
// reader shows the page. PDFThumbnail is cheaper when a thumbnail is all
// that is wanted.
func PDF(path string) (image.Image, error) {
	img, rotate, err := coverImage(path)
	if err != nil {
		return nil, err
	}
	return turn(img, rotate), nil
}

// coverImage returns the cover as stored, and the clockwise rotation, in
// degrees, that the page asks for on display.
func coverImage(path string) (img image.Image, rotate int, err error) {
	// pdfcpu panics on some malformed input rather than returning an error.
	// A scan of ten thousand books must not die on one of them.
	defer func() {
		if r := recover(); r != nil {
			img, rotate, err = nil, 0, fmt.Errorf("%w: pdf parser panic: %v", ErrNoCover, r)
		}
	}()

	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	// Failing costs only a cover, so pdfcpu gets far less room than its
	// defaults allow. ReadContext reads every object up front and allocates
	// a stream's declared /Length before reading it. No stream can be longer
	// than the file, so a tiny file claiming huge streams is refused rather
	// than holding gigabytes it never fills.
	conf.Limits.MaxStreamBytes = min(fi.Size(), conf.Limits.MaxStreamBytes)
	conf.Limits.MaxImageBytes = 4 * epub.MaxImagePixels
	conf.Limits.MaxImagePixels = epub.MaxImagePixels
	// Each cross-reference entry costs a table entry of a couple of hundred
	// bytes whether or not the file holds the object, and a compressed xref
	// stream spends about a byte on one: 10 KiB claiming a million objects
	// took 200 MiB. No real object takes less than a few bytes of file even
	// compressed, so the count follows the size.
	conf.Limits.MaxObjectCount = objectAllowance(fi.Size())
	conf.Limits.MaxXRefEntries = conf.Limits.MaxObjectCount
	// Object streams are the only streams ReadContext decodes with these
	// limits: their prologs while reading, and their objects when first
	// dereferenced. Each holds a few hundred small objects, so a few
	// megabytes is generous, and checkObjectStreams bounds their total.
	conf.Limits.MaxDecodeBytes = maxObjStmBytes
	conf.Limits.MaxObjectStreamFirst = 1 << 20
	// Read, not ReadValidateAndOptimize: validating and optimizing walks the
	// whole document, which took seconds on an ordinary PDF.
	rc, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	// pdfcpu parses every cross-reference entry at the offset it names, and
	// neither checks that the object there has the entry's number nor keeps
	// two entries from naming one offset. So a few kilobytes of compressed
	// xref can name one large object a hundred thousand times, and each is
	// read, allocated and parsed afresh: 7 KiB asked for 13 GiB. Metering the
	// reads bounds that work by the file's size whatever the xref says.
	//
	// One cost is out of reach from here: pdfcpu decodes a cross-reference
	// stream with no context (read.go, xRefStreamDict), so with its fixed
	// 512 MiB limit rather than these. A 400 KiB file can make one parse
	// hold about 900 MiB for a moment. It is bounded, and freed before the
	// read goes on, but fixing it needs pdfcpu to pass its limits through.
	mf := &meteredFile{rs: f, left: readAllowance(fi.Size()), cancel: cancel}
	ctx, err := pdfcpu.ReadWithContext(rc, mf, conf)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrNoCover, err)
	}
	if err := checkObjectStreams(ctx.XRefTable, objStmBudget); err != nil {
		return nil, 0, fmt.Errorf("%w: object streams: %v", ErrNoCover, err)
	}
	// An encrypted PDF that needs a password to open has already failed in
	// ReadContext. One with only an owner password, the usual print or copy
	// restriction on a published ebook, opens with the empty user password
	// and pdfcpu decrypts its streams, so it can still have a cover.
	if err := ctx.EnsurePageCount(); err != nil || ctx.PageCount < 1 {
		return nil, 0, fmt.Errorf("%w: no pages", ErrNoCover)
	}

	page, _, attrs, err := ctx.PageDict(1, false)
	if err != nil || page == nil || attrs == nil {
		return nil, 0, fmt.Errorf("%w: cannot read page 1", ErrNoCover)
	}
	pageW, pageH, rotate, ok := pageSize(attrs)
	if !ok {
		return nil, 0, fmt.Errorf("%w: page 1 has no size", ErrNoCover)
	}
	// The page must stand portrait as a reader shows it. A slide deck's
	// first slide is often a full-page picture, but a landscape thumbnail
	// in a book's portrait frame is cropped to a sliver of its middle,
	// which reads worse than the stand-in.
	shownW, shownH := pageW, pageH
	if rotate == 90 || rotate == 270 {
		shownW, shownH = pageH, pageW
	}
	if shownH < shownW {
		return nil, 0, fmt.Errorf("%w: page 1 is landscape", ErrNoCover)
	}

	// A page that sets visible text is a typeset page, or text laid over a
	// background, and either way its pictures are not a cover. Scans are
	// spared by visibleTextOps, which skips the invisible OCR layer.
	spend := &budget{left: contentBudget}
	content, err := pageContent(ctx.XRefTable, page, spend)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: cannot read page 1 content: %v", ErrNoCover, err)
	}
	imgs, text, err := scanPage(ctx.XRefTable, content, attrs.Resources, spend)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrNoCover, err)
	}
	if text > 0 {
		return nil, 0, fmt.Errorf("%w: page 1 sets text", ErrNoCover)
	}

	best, bestObj := (*types.StreamDict)(nil), 0
	bestArea := 0
	for _, c := range imgs {
		w, h := c.width, c.height
		// Divide rather than multiply: a file can declare sizes whose
		// product overflows.
		if w < minCoverSide || h < minCoverSide || w > epub.MaxImagePixels/h {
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
		return nil, 0, ErrNoCover
	}

	if err := boundImage(ctx.XRefTable, best); err != nil {
		return nil, 0, fmt.Errorf("%w: page 1 image: %v", ErrNoCover, err)
	}

	// ExtractImage rather than RenderImage: it prepares the filter pipeline
	// RenderImage assumes has already run (decant found this the hard way).
	extracted, err := pdfcpu.ExtractImage(ctx, best, false, "", bestObj, false)
	if err != nil || extracted == nil || extracted.Reader == nil {
		return nil, 0, fmt.Errorf("%w: page 1 image will not extract", ErrNoCover)
	}
	switch extracted.FileType {
	case "jpg", "png", "tif":
	default:
		// JPEG 2000 and JBIG2 have no pure-Go decoder.
		return nil, 0, fmt.Errorf("%w: page 1 image is %s", ErrNoCover, extracted.FileType)
	}
	data, err := io.ReadAll(io.LimitReader(extracted.Reader, maxCoverBytes))
	if err != nil || len(data) == 0 {
		return nil, 0, fmt.Errorf("%w: page 1 image is empty", ErrNoCover)
	}
	// The dictionary's Width and Height were checked above, but a JPEG is
	// passed through as it is stored, and its own header is what the decoder
	// believes. A file that disagrees with itself must not get to allocate
	// gigabytes: a crash here is a restart loop under a supervisor.
	if err := epub.CheckImageSize(data); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrNoCover, err)
	}
	img, _, err = image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: decode page 1 image: %v", ErrNoCover, err)
	}
	return img, rotate, nil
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
//
// Only XObjects that a content stream names with Do are looked at. A page's
// resources can list far more than it draws, inherited from the page tree.
func scanPage(xt *model.XRefTable, content []byte, res types.Dict, spend *budget) (imgs []candidate, text int, spent error) {
	seen := map[int]bool{}
	var walk func(content []byte, res types.Dict, depth int)
	walk = func(content []byte, res types.Dict, depth int) {
		if spent != nil {
			return
		}
		n, drawn := scanContent(content)
		text += n
		if res == nil || len(drawn) == 0 {
			return
		}
		xobjs, err := xt.DereferenceDict(res["XObject"])
		if err != nil || xobjs == nil {
			return
		}
		for _, nm := range drawn {
			ref, ok := xobjs[nm].(types.IndirectRef)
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
				// A form that cannot be read in full, because it overruns
				// the budget or will not decode, may hold text this page
				// sets, so the page is not taken for a cover.
				if derr := spend.decode(sd, maxFormBytes); derr != nil {
					// Not err: the walk declares its own, which would
					// swallow this.
					spent = derr
					return
				}
				// A form without resources of its own uses the page's.
				inner, _ := xt.DereferenceDict(sd.Dict["Resources"])
				if inner == nil {
					inner = res
				}
				walk(sd.Content, inner, depth+1)
			}
		}
	}
	walk(content, res, 0)
	return imgs, text, spent
}

// pageContent returns page 1's content streams joined, decoded within the
// budget. pdfcpu's PageContent would do the same with no total limit.
func pageContent(xt *model.XRefTable, page types.Dict, spend *budget) ([]byte, error) {
	o, err := xt.Dereference(page["Contents"])
	if err != nil {
		return nil, err
	}
	var refs []types.Object
	switch v := o.(type) {
	case nil:
		return nil, nil // a blank page
	case types.Array:
		refs = v
	case types.StreamDict:
		refs = []types.Object{page["Contents"]}
	default:
		return nil, fmt.Errorf("page contents are a %T", o)
	}
	var out []byte
	for _, r := range refs {
		sd, _, err := xt.DereferenceStreamDict(r)
		if err != nil {
			return nil, err
		}
		if sd == nil {
			continue
		}
		if err := spend.decode(sd, contentBudget); err != nil {
			return nil, err
		}
		out = append(out, sd.Content...)
		out = append(out, '\n')
	}
	return out, nil
}

// boundImage decodes the chosen image within a limit its size justifies,
// and tries the streams pdfcpu will decode alongside it the same way.
//
// pdfcpu's image extraction decodes with its fixed 512 MiB ceiling whatever
// the dictionary says, so a 600x900 image whose stream inflates to hundreds
// of megabytes passes every size check. Decoded here first, the image keeps
// its content and pdfcpu reuses it. A soft mask, stencil mask or colour
// table is fetched afresh by pdfcpu, so for those a bounded trial decode of
// a copy decides: one that would overrun means no cover.
func boundImage(xt *model.XRefTable, sd *types.StreamDict) error {
	w, h := dimension(xt, sd.Dict, "Width"), dimension(xt, sd.Dict, "Height")
	// Components default to the most a common colour space has; CCITT and
	// some damaged images name none.
	comp := 4
	if n, err := pdfcpu.ColorSpaceComponents(xt, sd); err == nil && n > 0 {
		comp = n
	}
	bpc := 8
	if v := dimension(xt, sd.Dict, "BitsPerComponent"); v != 0 {
		bpc = v
	}
	if bpc < 1 || bpc > 16 || comp > 32 {
		return fmt.Errorf("%dx%d image has %d components of %d bits", w, h, comp, bpc)
	}
	// w*h is at most epub.MaxImagePixels here, so this cannot overflow.
	need := (int64(w)*int64(comp)*int64(bpc) + 7) / 8 * int64(h)
	// Headroom for filters whose output is not exactly the pixels, such as a
	// JPEG at maximum quality passed through undecoded.
	limit := min(need+need/4+1<<20, int64(4*epub.MaxImagePixels))

	if n := len(sd.FilterPipeline); n > 0 && sd.FilterPipeline[n-1].Name == filter.DCT {
		// pdfcpu decodes a CMYK JPEG and passes any other through. Tell the
		// decoder which this is, as pdfcpu does, so the result is the same.
		sd.CSComponents = comp
	}
	if err := sd.DecodeWithLimit(limit); err != nil {
		return err
	}

	for _, key := range []string{"SMask", "Mask"} {
		if err := tryDecode(xt, sd.Dict[key], limit); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	if cs, err := xt.Dereference(sd.Dict["ColorSpace"]); err == nil {
		if arr, ok := cs.(types.Array); ok && len(arr) >= 4 {
			if n, ok := arr[0].(types.Name); ok && n == "Indexed" {
				if err := tryDecode(xt, arr[3], maxLookupBytes); err != nil {
					return fmt.Errorf("colour table: %w", err)
				}
			}
		}
	}
	return nil
}

// tryDecode decodes o, when it is a stream, within limit. pdfcpu hands back
// a fresh copy of a stream each time it is dereferenced, so this spends only
// the trial's own memory.
func tryDecode(xt *model.XRefTable, o types.Object, limit int64) error {
	if o == nil {
		return nil
	}
	sd, _, err := xt.DereferenceStreamDict(o)
	if err != nil || sd == nil {
		// Not a stream: a /Mask colour-key array, or nothing at all.
		return nil
	}
	return sd.DecodeWithLimit(limit)
}

// pageSize returns the page box as the content is drawn into it, before
// /Rotate, and the rotation, normalised to 0, 90, 180 or 270.
//
// The image is compared with the unrotated box because that is the space it
// is drawn in: a portrait scan stored landscape with /Rotate 90 draws a
// landscape image across a landscape box. The rotation is applied to the
// decoded image afterwards, so the thumbnail stands the way a reader shows
// the page.
func pageSize(a *model.InheritedPageAttrs) (w, h float64, rotate int, ok bool) {
	box := a.CropBox
	if box == nil {
		box = a.MediaBox
	}
	if box == nil {
		return 0, 0, 0, false
	}
	w, h = math.Abs(box.Width()), math.Abs(box.Height())
	if w == 0 || h == 0 {
		return 0, 0, 0, false
	}
	rotate = ((a.Rotate % 360) + 360) % 360
	if rotate%90 != 0 {
		rotate = 0 // /Rotate must be a multiple of 90; ignore anything else
	}
	return w, h, rotate, true
}

// turn rotates img clockwise by degrees, which is 0, 90, 180 or 270: the
// direction /Rotate turns a page for display.
func turn(img image.Image, degrees int) image.Image {
	if degrees == 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.RGBA
	if degrees == 180 {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.At(b.Min.X+x, b.Min.Y+y)
			switch degrees {
			case 90:
				dst.Set(h-1-y, x, c)
			case 180:
				dst.Set(w-1-x, h-1-y, c)
			case 270:
				dst.Set(y, w-1-x, c)
			}
		}
	}
	return dst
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
