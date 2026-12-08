package epub

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"path"
	"strings"

	"image/color"
	"image/jpeg"

	"golang.org/x/image/draw"

	// Decoders for the other formats that appear as EPUB cover art.
	_ "image/gif"
	_ "image/png"

	_ "golang.org/x/image/webp"
)

// DefaultThumbnailWidth is the width of cover thumbnails stored in the index.
const DefaultThumbnailWidth = 256

// thumbnailQuality is the JPEG quality of stored thumbnails. Cover art is
// photographic, which PNG compresses badly: on a real 706-book library PNG
// thumbnails averaged 160 KB and grew the index from 1.2 MB to 114 MB.
const thumbnailQuality = 82

// Cover images larger than this are almost certainly not cover images.
const maxCoverSize = 64 << 20

// MaxImagePixels bounds the images shelf decodes. The byte limits bound what
// is read, not what it decodes to: a PNG of one flat colour at 60000x60000
// compresses to a few hundred kilobytes and decodes to 14 GB. Books arrive by
// upload and by mail, so one crafted file must not be able to take the
// process down. Fifty megapixels is past any real cover or illustration.
const MaxImagePixels = 50_000_000

// ErrImageTooLarge is an image whose dimensions exceed MaxImagePixels.
var ErrImageTooLarge = errors.New("epub: image dimensions too large to decode")

// CheckImageSize reads only an image's header and refuses one that would
// decode past MaxImagePixels. An image whose header does not parse is left
// for the decoder to report.
func CheckImageSize(data []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return fmt.Errorf("%w: %dx%d", ErrImageTooLarge, cfg.Width, cfg.Height)
	}
	return nil
}

// CoverPath returns the archive-relative path of the cover image.
//
// Resolution order: the EPUB 3 cover-image property, then the EPUB 2
// <meta name="cover"> manifest pointer, then a name-based guess. The guess
// matters because a large share of real EPUBs declare neither.
func (f *File) CoverPath() (string, error) {
	for _, it := range f.pkg.Manifest {
		if it.hasProperty("cover-image") && it.Href != "" {
			return f.resolveHref(it.Href), nil
		}
	}

	if id := f.pkg.CoverID; id != "" {
		for _, it := range f.pkg.Manifest {
			if it.ID == id && it.Href != "" {
				return f.resolveHref(it.Href), nil
			}
		}
	}

	// Last resort: an image whose id or filename says "cover".
	for _, it := range f.pkg.Manifest {
		if !strings.HasPrefix(it.MediaType, "image/") || it.Href == "" {
			continue
		}
		base := strings.ToLower(path.Base(it.Href))
		if strings.Contains(strings.ToLower(it.ID), "cover") || strings.Contains(base, "cover") {
			return f.resolveHref(it.Href), nil
		}
	}
	return "", ErrNoCover
}

// CoverImage decodes the cover image.
func (f *File) CoverImage() (image.Image, error) {
	p, err := f.CoverPath()
	if err != nil {
		return nil, err
	}

	data, err := f.readEntry(p, maxCoverSize)
	if err != nil {
		// A manifest that points at a missing file is common enough in the
		// wild that it should read as "no cover", not as a corrupt archive.
		return nil, fmt.Errorf("%w: declared cover %s is missing", ErrNoCover, p)
	}

	if err := CheckImageSize(data); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrNoCover, p, err)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: decode %s: %v", ErrNoCover, p, err)
	}
	return img, nil
}

// CoverThumbnail returns the cover downscaled to width, encoded as JPEG. It
// never upscales: a cover smaller than the target keeps its own size.
func (f *File) CoverThumbnail(width int) ([]byte, error) {
	img, err := f.CoverImage()
	if err != nil {
		return nil, err
	}
	return ThumbnailJPEG(img, width)
}

// ThumbnailJPEG downscales img to width, never upscaling, and encodes it the
// way every cover in the index is stored. Covers of other formats go through
// it too, so the index holds one kind of thumbnail.
func ThumbnailJPEG(img image.Image, width int) ([]byte, error) {
	if width <= 0 {
		width = DefaultThumbnailWidth
	}
	// The pixel limit allows a 300x166000 strip, which scales to a 256-wide
	// thumbnail of 36 million pixels, flattened into a second copy before
	// JPEG refuses it for passing 65535 rows. No cover is that shape.
	if b := img.Bounds(); b.Dx() <= 0 || b.Dy() <= 0 ||
		b.Dy() > maxCoverAspect*b.Dx() || b.Dx() > maxCoverAspect*b.Dy() {
		return nil, fmt.Errorf("%w: a %dx%d image is not cover-shaped", ErrNoCover, b.Dx(), b.Dy())
	}
	return encodeThumbnail(Thumbnail(img, width))
}

// maxCoverAspect is the most one side of a cover may exceed the other by.
// It bounds a thumbnail at DefaultThumbnailWidth to 4096 rows.
const maxCoverAspect = 16

// Thumbnail scales img to the given width, preserving aspect ratio. Images
// already narrower than width are returned unchanged.
func Thumbnail(img image.Image, width int) image.Image {
	b := img.Bounds()
	if b.Dx() <= width || b.Dx() == 0 {
		return img
	}

	height := int(float64(b.Dy()) * float64(width) / float64(b.Dx()))
	if height < 1 {
		height = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	// CatmullRom is slower than the alternatives but cover art is downscaled
	// once at import and then looked at repeatedly.
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

// encodeThumbnail encodes a thumbnail as 8-bit JPEG.
//
// The image is drawn onto white first. JPEG has no alpha channel, and the
// encoder drops alpha rather than compositing it, so a cover with transparent
// areas would otherwise come out with black ones. Drawing into a fresh RGBA
// also brings a 16-bit source down to 8 bits, which is all a thumbnail needs.
func encodeThumbnail(img image.Image) ([]byte, error) {
	b := img.Bounds()
	flat := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, b.Min, draw.Over)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: thumbnailQuality}); err != nil {
		return nil, fmt.Errorf("encode cover thumbnail: %w", err)
	}
	return buf.Bytes(), nil
}
