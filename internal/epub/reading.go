package epub

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// Reading support: the spine, the table of contents, and the archive's
// resources, for a reader that renders a book's content documents itself.

// MaxResourceSize bounds a single resource served to the reader. Resource
// holds the whole entry in memory for each request, so the cap is what one
// request can make the server allocate. The largest legitimate entries in a
// reflowable book are full-page images and embedded fonts, a few MiB each;
// 32 MiB leaves an order of magnitude of headroom and matches the package
// document limit. Audio and video in EPUB 3 media overlays can exceed it and
// are refused.
const MaxResourceSize = 32 << 20

// maxNavSize bounds a navigation document (nav or NCX). Both are text; a
// table of contents for a book with thousands of sections is still well
// under a megabyte.
const maxNavSize = 8 << 20

// Errors returned by Resource.
var (
	ErrResourceNotFound = errors.New("epub: resource not declared in the manifest")
	ErrResourceTooLarge = errors.New("epub: resource too large to serve")
)

// SpineItem is one document in the book's reading order.
type SpineItem struct {
	ID        string
	Path      string // archive path, usable with Resource
	MediaType string
	// Linear is false for itemrefs marked linear="no": content such as
	// footnotes or answer keys reached by link rather than by paging.
	Linear bool
	// Size is the entry's uncompressed size, 0 if the archive lacks it. It
	// weights spine items when turning a position into a percentage.
	Size int64
}

// Spine returns the spine in reading order. Itemrefs naming no manifest item
// are skipped. Items whose archive entry is missing are kept with Size 0, so
// that the index of every later item, which XPointers address by, does not
// depend on whether an earlier file happens to be present.
func (f *File) Spine() []SpineItem {
	byID := make(map[string]ManifestItem, len(f.pkg.Manifest))
	for _, it := range f.pkg.Manifest {
		if it.ID != "" {
			if _, dup := byID[it.ID]; !dup {
				byID[it.ID] = it
			}
		}
	}
	out := make([]SpineItem, 0, len(f.pkg.Spine))
	for _, ref := range f.pkg.Spine {
		it, ok := byID[ref.IDRef]
		if !ok || it.Href == "" {
			continue
		}
		si := SpineItem{
			ID:        it.ID,
			Path:      f.resolveHref(it.Href),
			MediaType: it.MediaType,
			Linear:    ref.Linear,
		}
		if e := f.entry(si.Path); e != nil {
			si.Path = path.Clean(e.Name)
			si.Size = int64(e.UncompressedSize64)
		}
		out = append(out, si)
	}
	return out
}

// TOCEntry is one entry in the table of contents.
type TOCEntry struct {
	Title    string
	Path     string // archive path; empty for a heading with no link
	Fragment string // the id after '#', without it
	Children []TOCEntry
}

// TOC returns the table of contents: the EPUB 3 navigation document's toc
// nav, falling back to the EPUB 2 NCX. A broken navigation document never
// fails anything; TOC returns whatever it could parse, possibly nothing.
func (f *File) TOC() []TOCEntry {
	for _, it := range f.pkg.Manifest {
		if !it.hasProperty("nav") || it.Href == "" {
			continue
		}
		p := f.resolveHref(it.Href)
		data, err := f.readEntry(p, maxNavSize)
		if err != nil {
			break
		}
		if toc := f.parseNav(p, data); len(toc) > 0 {
			return toc
		}
		break
	}

	var ncx *ManifestItem
	for i, it := range f.pkg.Manifest {
		if f.pkg.SpineTOC != "" && it.ID == f.pkg.SpineTOC {
			ncx = &f.pkg.Manifest[i]
			break
		}
	}
	if ncx == nil {
		for i, it := range f.pkg.Manifest {
			if it.MediaType == "application/x-dtbncx+xml" {
				ncx = &f.pkg.Manifest[i]
				break
			}
		}
	}
	if ncx == nil || ncx.Href == "" {
		return nil
	}
	p := f.resolveHref(ncx.Href)
	data, err := f.readEntry(p, maxNavSize)
	if err != nil {
		return nil
	}
	return f.parseNCX(p, data)
}

// tocNode builds the tree with pointers while parsing; TOCEntry values are
// produced at the end.
type tocNode struct {
	e    TOCEntry
	kids []*tocNode
}

func (n *tocNode) entry() TOCEntry {
	e := n.e
	for _, k := range n.kids {
		e.Children = append(e.Children, k.entry())
	}
	return e
}

// tocTree collects nodes from a stack-based parse. Close attaches a finished
// node to its parent, or to the roots, dropping nodes with neither a title
// nor children: a stray empty <li> is markup noise, not a chapter.
type tocTree struct {
	roots []*tocNode
	stack []*tocNode
	// skipped counts entries opened past maxTOCDepth, which are dropped: a
	// hostile navigation document nested a million deep would otherwise
	// become a tree every later step (JSON, the web UI) recurses through.
	skipped int
}

// maxTOCDepth bounds the table of contents' nesting. Real books use two or
// three levels.
const maxTOCDepth = 32

func (t *tocTree) open() {
	if len(t.stack) >= maxTOCDepth {
		t.skipped++
		return
	}
	t.stack = append(t.stack, &tocNode{})
}

func (t *tocTree) top() *tocNode {
	if len(t.stack) == 0 {
		return nil
	}
	return t.stack[len(t.stack)-1]
}

func (t *tocTree) close() {
	if t.skipped > 0 {
		t.skipped--
		return
	}
	if len(t.stack) == 0 {
		return
	}
	n := t.stack[len(t.stack)-1]
	t.stack = t.stack[:len(t.stack)-1]
	if n.e.Title == "" && len(n.kids) == 0 {
		return
	}
	if n.e.Title == "" {
		// Children with no label of their own: hoist them rather than
		// inventing an untitled level.
		if p := t.top(); p != nil {
			p.kids = append(p.kids, n.kids...)
		} else {
			t.roots = append(t.roots, n.kids...)
		}
		return
	}
	if p := t.top(); p != nil {
		p.kids = append(p.kids, n)
	} else {
		t.roots = append(t.roots, n)
	}
}

func (t *tocTree) result() []TOCEntry {
	for len(t.stack) > 0 {
		t.close()
	}
	out := make([]TOCEntry, 0, len(t.roots))
	for _, n := range t.roots {
		out = append(out, n.entry())
	}
	return out
}

// parseNav reads the <nav epub:type="toc"> list of an EPUB 3 navigation
// document: nested <ol>/<li>, each <li> labelled by an <a href> or, for an
// unlinked heading, a <span>.
func (f *File) parseNav(navPath string, data []byte) []TOCEntry {
	dec := newHTMLDecoder(data)
	var (
		tree     tocTree
		depth    int // element depth in the document
		navDepth = -1
		capture  *tocNode // the li whose label is being read
		capDepth int
		label    strings.Builder
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break // EOF or damage: keep what was read
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			name := strings.ToLower(t.Name.Local)
			if navDepth < 0 {
				if name == "nav" && isTOCNav(t.Attr) {
					navDepth = depth
				}
				continue
			}
			switch {
			case capture != nil:
				// Markup inside a label (<a><span>…</span></a>) is part of it.
			case name == "li":
				tree.open()
			case name == "a" || name == "span":
				if n := tree.top(); n != nil && n.e.Title == "" {
					capture, capDepth = n, depth
					label.Reset()
					if name == "a" {
						if p, frag, ok := f.resolveFrom(navPath, attrValue(t.Attr, "href")); ok {
							n.e.Path, n.e.Fragment = p, frag
						}
					}
				}
			}
		case xml.EndElement:
			if navDepth >= 0 {
				name := strings.ToLower(t.Name.Local)
				switch {
				case capture != nil && depth == capDepth:
					capture.e.Title = collapseSpace(label.String())
					capture = nil
				case capture == nil && name == "li":
					tree.close()
				case depth == navDepth:
					return tree.result()
				}
			}
			depth--
		case xml.CharData:
			if capture != nil {
				label.Write(t)
			}
		}
	}
	if capture != nil {
		capture.e.Title = collapseSpace(label.String())
	}
	return tree.result()
}

// isTOCNav reports whether a <nav> is the toc nav. The epub: prefix arrives
// either resolved to its namespace or, when undeclared, as the bare prefix,
// so only the local name is compared.
func isTOCNav(attrs []xml.Attr) bool {
	for _, a := range attrs {
		if a.Name.Local == "type" {
			for _, v := range strings.Fields(a.Value) {
				if v == "toc" {
					return true
				}
			}
		}
	}
	return false
}

// parseNCX reads the navMap of an EPUB 2 NCX: nested <navPoint>s, each with
// <navLabel><text> and <content src>.
func (f *File) parseNCX(ncxPath string, data []byte) []TOCEntry {
	dec := newHTMLDecoder(data)
	var (
		tree    tocTree
		inMap   bool
		inLabel bool
		inText  bool
		label   strings.Builder
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "navMap":
				inMap = true
			case "navPoint":
				if inMap {
					tree.open()
				}
			case "navLabel":
				if n := tree.top(); inMap && n != nil && n.e.Title == "" {
					inLabel = true
					label.Reset()
				}
			case "text":
				inText = inLabel
			case "content":
				if n := tree.top(); inMap && n != nil && n.e.Path == "" {
					if p, frag, ok := f.resolveFrom(ncxPath, attrValue(t.Attr, "src")); ok {
						n.e.Path, n.e.Fragment = p, frag
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "navMap":
				return tree.result()
			case "navPoint":
				if inMap {
					tree.close()
				}
			case "navLabel":
				if inLabel {
					if n := tree.top(); n != nil {
						n.e.Title = collapseSpace(label.String())
					}
					inLabel = false
				}
			case "text":
				inText = false
			}
		case xml.CharData:
			if inText {
				label.Write(t)
			}
		}
	}
	return tree.result()
}

// resolveFrom resolves an href found in the document at base to an archive
// path and fragment. External links (any URL scheme) and paths escaping the
// archive are not ok. An empty path means the base document itself.
func (f *File) resolveFrom(base, href string) (p, frag string, ok bool) {
	href = strings.TrimSpace(href)
	if i := strings.IndexByte(href, '#'); i >= 0 {
		frag = unescapeHref(href[i+1:])
		href = href[:i]
	}
	if i := strings.IndexByte(href, '?'); i >= 0 {
		href = href[:i]
	}
	if i := strings.IndexByte(href, ':'); i >= 0 && !strings.Contains(href[:i], "/") {
		return "", "", false
	}
	if href == "" {
		return base, frag, true
	}
	href = unescapeHref(href)
	if strings.HasPrefix(href, "/") {
		p = path.Clean(strings.TrimPrefix(href, "/"))
	} else {
		p = path.Clean(path.Join(path.Dir(base), href))
	}
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", "", false
	}
	if e := f.entry(p); e != nil {
		p = path.Clean(e.Name)
	}
	return p, frag, true
}

// Resource returns an archive entry for the reader to serve, with its
// manifest media type. Only entries the manifest declares are served: that
// excludes the package document and META-INF (container, encryption,
// rights), which a reader never needs and which may carry font obfuscation
// keys or DRM metadata. The path is cleaned and must stay inside the archive.
func (f *File) Resource(name string) (data []byte, mediaType string, err error) {
	if name == "" || strings.ContainsRune(name, '\\') || strings.ContainsRune(name, 0) {
		return nil, "", ErrResourceNotFound
	}
	p := path.Clean(strings.TrimPrefix(name, "/"))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") ||
		strings.EqualFold(p, f.opfPath) || strings.HasPrefix(strings.ToUpper(p), "META-INF/") {
		return nil, "", ErrResourceNotFound
	}

	declared := false
	for _, it := range f.pkg.Manifest {
		if it.Href != "" && strings.EqualFold(f.resolveHref(it.Href), p) {
			declared, mediaType = true, it.MediaType
			break
		}
	}
	if !declared {
		return nil, "", ErrResourceNotFound
	}
	e := f.entry(p)
	if e == nil {
		return nil, "", fmt.Errorf("%w: %s", ErrMissingEntry, p)
	}
	if e.UncompressedSize64 > MaxResourceSize {
		return nil, "", fmt.Errorf("%w: %s is %d bytes", ErrResourceTooLarge, p, e.UncompressedSize64)
	}
	// The header's size is the archive's claim, not a fact; read one byte
	// past the cap so a lying header is caught too.
	data, err = f.readEntry(p, MaxResourceSize+1)
	if err != nil {
		return nil, "", err
	}
	if len(data) > MaxResourceSize {
		return nil, "", fmt.Errorf("%w: %s", ErrResourceTooLarge, p)
	}
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return data, mediaType, nil
}

// newHTMLDecoder is the lenient decoder for content and navigation
// documents: real books contain HTML entities, unclosed void elements and
// charset declarations that do not match their bytes.
func newHTMLDecoder(data []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	return dec
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
