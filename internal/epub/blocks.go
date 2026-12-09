package epub

import (
	"encoding/xml"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// maxDocumentSize bounds how much of one spine document text extraction
// reads. A chapter is rarely past a megabyte; a document larger than this is
// read up to the cap and the rest ignored, so one hostile entry cannot make a
// search allocate without limit.
const maxDocumentSize = 16 << 20

// maxElementDepth bounds element nesting during extraction. Every element
// keeps its whole path from <body>, so memory grows with the square of the
// depth: a few hundred kilobytes of unclosed <i> would otherwise ask for
// tens of gigabytes. Real books nest a few dozen deep; extraction stops at
// this depth and keeps what it read, as it does at any other damage.
const maxElementDepth = 256

// Search limits. The read budget bounds the whole book: a crafted archive can
// declare thousands of spine documents each near maxDocumentSize, and a
// search stops quietly once it has read this much rather than grinding
// through all of them.
const (
	defaultSearchLimit = 50
	maxSearchLimit     = 500
	searchReadBudget   = 256 << 20
	snippetContext     = 80 // runes either side of a match
)

// blockTags are the elements whose text forms its own block. Containers
// that normally hold only whitespace (ul, table, tr, section) are listed
// too: their stray direct text is still text, and whitespace-only runs are
// dropped anyway.
var blockTags = map[string]bool{
	"p": true, "div": true, "li": true, "blockquote": true, "pre": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"td": true, "th": true, "dt": true, "dd": true, "dl": true,
	"figcaption": true, "figure": true, "caption": true,
	"ul": true, "ol": true, "table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true,
	"section": true, "article": true, "aside": true, "header": true, "footer": true,
	"nav": true, "main": true, "address": true, "hr": true, "body": true,
}

// skipTags hold no reading text. Their elements still count as siblings.
var skipTags = map[string]bool{"script": true, "style": true, "head": true, "template": true}

// Block is one block-level run of a spine document's text.
type Block struct {
	XPointer string // the block element, e.g. /body/DocFragment[2]/body/div[2]/p[3]
	Text     string // whitespace collapsed and trimmed
}

// elemFrame is an open element during extraction.
type elemFrame struct {
	steps     []XPathStep
	counts    map[string]int // element children seen so far, by name
	owner     *elemFrame     // nearest block ancestor-or-self, whose run text joins
	skip      bool
	textCount int  // text-node children
	inText    bool // the previous child token was character data
	run       *rawBlock
}

// srcPos locates one rune of a block's text in the document: the text node
// it came from and its code-point offset there. node is -1 for the space a
// <br> contributes.
type srcPos struct {
	node int32
	off  int32
}

type rawBlock struct {
	steps  []XPathStep
	text   []rune
	src    []srcPos
	offset int64 // byte offset in the document where the text starts
}

// docText is a spine document's extracted text.
type docText struct {
	spine  int
	blocks []rawBlock
	nodes  []*elemFrame // per text node, its parent element
	size   int64        // bytes parsed
}

// Blocks returns the text of spine document spineIndex (0-based, as Spine
// returns them) as block-level runs, in document order. Parsing is lenient:
// a document that stops parsing part way returns the blocks before the
// damage, and a non-HTML spine item (an SVG page, say) returns none.
func (f *File) Blocks(spineIndex int) ([]Block, error) {
	spine := f.Spine()
	if spineIndex < 0 || spineIndex >= len(spine) {
		return nil, fmt.Errorf("epub: spine index %d out of range (%d items)", spineIndex, len(spine))
	}
	d, err := f.docText(spine, spineIndex)
	if err != nil || d == nil {
		return nil, err
	}
	out := make([]Block, len(d.blocks))
	for i, b := range d.blocks {
		out[i] = Block{
			XPointer: XPointer{Spine: spineIndex, Steps: b.steps}.String(),
			Text:     string(b.text),
		}
	}
	return out, nil
}

func isHTMLMedia(mt string) bool {
	mt = strings.ToLower(mt)
	return strings.Contains(mt, "html") || mt == "application/x-dtbook+xml"
}

func (f *File) docText(spine []SpineItem, i int) (*docText, error) {
	if !isHTMLMedia(spine[i].MediaType) {
		return nil, nil
	}
	data, err := f.readEntry(spine[i].Path, maxDocumentSize)
	if err != nil {
		return nil, err
	}
	d := extractText(data)
	d.spine = i
	return d, nil
}

// extractText walks a content document collecting block runs. Element paths
// are counted the way a browser's XHTML DOM would see the same bytes, which
// is what the reader resolves XPointers against.
func extractText(data []byte) *docText {
	d := &docText{size: int64(len(data))}
	dec := newHTMLDecoder(data)

	var (
		stack   []*elemFrame
		body    *elemFrame
		curNode int32 = -1
		curOff  int32
		prevOff int64
	)
	top := func() *elemFrame {
		if len(stack) == 0 {
			return nil
		}
		return stack[len(stack)-1]
	}
	flush := func(fr *elemFrame) {
		r := fr.run
		if r == nil {
			return
		}
		fr.run = nil
		if n := len(r.text); n > 0 && r.text[n-1] == ' ' {
			r.text, r.src = r.text[:n-1], r.src[:n-1]
		}
		if len(r.text) > 0 {
			d.blocks = append(d.blocks, *r)
		}
	}
	// appendRune adds one rune to the owner's run, collapsing whitespace.
	appendRune := func(owner *elemFrame, r rune, pos srcPos) {
		space := unicode.IsSpace(r)
		run := owner.run
		if run == nil {
			if space {
				return
			}
			run = &rawBlock{steps: owner.steps, offset: prevOff}
			owner.run = run
		}
		if space {
			if run.text[len(run.text)-1] == ' ' {
				return
			}
			r = ' '
		}
		run.text = append(run.text, r)
		run.src = append(run.src, pos)
	}

loop:
	for {
		prevOff = dec.InputOffset() // where the next token starts
		tok, err := dec.Token()
		if err != nil {
			break // EOF or damage: keep what was read
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			parent := top()
			fr := &elemFrame{}
			switch {
			case body == nil:
				if name == "body" {
					body = fr
					fr.owner = fr
				} else {
					fr.skip = true // outside <body>: never collected
				}
			case parent == nil:
				break loop // past </body>
			case len(stack) >= maxElementDepth:
				break loop
			default:
				parent.inText = false
				if parent.counts == nil {
					parent.counts = map[string]int{}
				}
				parent.counts[name]++
				fr.steps = append(append([]XPathStep(nil), parent.steps...), XPathStep{Name: name, Index: parent.counts[name]})
				fr.skip = parent.skip || skipTags[name]
				fr.owner = parent.owner
				if blockTags[name] && !fr.skip {
					// A block starting inside another ends the outer's
					// current run: its text before and after are separate.
					flush(parent.owner)
					fr.owner = fr
				}
				if name == "br" && !fr.skip && parent.owner != nil {
					appendRune(parent.owner, ' ', srcPos{node: -1})
				}
			}
			if body != nil {
				stack = append(stack, fr)
			}
		case xml.EndElement:
			fr := top()
			if fr == nil {
				continue
			}
			stack = stack[:len(stack)-1]
			if fr.owner == fr {
				flush(fr)
			}
			if fr == body {
				break loop
			}
			if p := top(); p != nil {
				p.inText = false
			}
		case xml.CharData:
			fr := top()
			if fr == nil || fr.skip || fr.owner == nil {
				break
			}
			if !fr.inText {
				fr.inText = true
				fr.textCount++
				d.nodes = append(d.nodes, fr)
				curNode, curOff = int32(len(d.nodes)-1), 0
			}
			for _, r := range string(t) {
				appendRune(fr.owner, r, srcPos{node: curNode, off: curOff})
				curOff++
			}
		default:
			// Comments and processing instructions split text nodes in the
			// DOM, so the next character data is a new node.
			if fr := top(); fr != nil {
				fr.inText = false
			}
		}
	}
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].owner == stack[i] {
			flush(stack[i])
		}
	}
	return d
}

// Hit is one search match.
type Hit struct {
	SpineIndex int    // 0-based
	XPointer   string // block, or text position where it is unambiguous
	// XPointerEnd is the text position just past the match, when the match
	// ends in the same text node it starts in and XPointer is a text
	// position; empty otherwise. It is computed from the source offsets
	// because the match is found in whitespace-collapsed text, so the
	// start's offset plus the match's length falls short wherever the
	// source has a line break or a run of spaces inside the match.
	XPointerEnd string
	Snippet     string
	// MatchStart and MatchEnd delimit the match in Snippet, in UTF-16 code
	// units so the browser can slice the string directly.
	MatchStart int
	MatchEnd   int
	// Percentage is the approximate position in the whole book, 0 to 1,
	// weighting spine documents by uncompressed size.
	Percentage float64
}

// Search finds query in the book's text, in reading order, stopping at limit
// hits (limit <= 0 means a default; it is capped). Matching folds case after
// NFC normalisation and treats any run of whitespace as one space; it
// matches within a block, so a phrase split across inline markup
// (<p>foo <em>bar</em></p>) is found but one spanning two paragraphs is
// not. Search stops quietly, returning what it found, once it has read its
// byte budget.
func (f *File) Search(query string, limit int) ([]Hit, error) {
	q := foldString(collapseSpace(query))
	if q == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	limit = min(limit, maxSearchLimit)

	spine := f.Spine()
	var total int64
	for _, s := range spine {
		total += s.Size
	}

	var (
		hits   []Hit
		before int64
		read   int64
	)
	for i, item := range spine {
		if read >= searchReadBudget {
			break
		}
		d, err := f.docText(spine, i)
		if err != nil || d == nil {
			// A missing or unreadable chapter does not end the search.
			before += item.Size
			continue
		}
		read += d.size
		for _, b := range d.blocks {
			folded, starts, ends := foldRunes(b.text)
			from := 0
			for {
				j := strings.Index(folded[from:], q)
				if j < 0 {
					break
				}
				ms, me := starts[from+j], ends[from+j+len(q)-1]
				from += j + len(q)

				h := Hit{SpineIndex: i, XPointer: d.pointer(b, ms), XPointerEnd: d.endPointer(b, ms, me)}
				h.Snippet, h.MatchStart, h.MatchEnd = snippet(b.text, ms, me)
				h.Percentage = percentage(before, item.Size, total, len(spine), i, b.offset, d.size)
				hits = append(hits, h)
				if len(hits) >= limit {
					return hits, nil
				}
			}
		}
		before += item.Size
	}
	return hits, nil
}

// pointer is the XPointer for rune r of block b: a text position when the
// rune's text node is the only text child of its element, since then the
// pointer means the same node in a browser's DOM and in CREngine's (which
// drops whitespace-only text nodes and so numbers them differently), and
// otherwise the block element.
func (d *docText) pointer(b rawBlock, r int) string {
	x := XPointer{Spine: d.spine, Steps: b.steps}
	if r < len(b.src) {
		if p := b.src[r]; p.node >= 0 {
			if parent := d.nodes[p.node]; parent.textCount == 1 {
				x = XPointer{Spine: d.spine, Steps: parent.steps, HasText: true, TextIndex: 1, Offset: int(p.off)}
			}
		}
	}
	return x.String()
}

// endPointer is the text position one past rune me-1 of block b, when runes
// ms and me-1 come from the same text node and that node is the only text
// child of its element (the condition under which pointer writes a text
// position); otherwise empty.
func (d *docText) endPointer(b rawBlock, ms, me int) string {
	if ms < 0 || me <= ms || me > len(b.src) {
		return ""
	}
	first, last := b.src[ms], b.src[me-1]
	if first.node < 0 || last.node != first.node {
		return ""
	}
	parent := d.nodes[last.node]
	if parent.textCount != 1 {
		return ""
	}
	return XPointer{Spine: d.spine, Steps: parent.steps, HasText: true, TextIndex: 1, Offset: int(last.off) + 1}.String()
}

func percentage(before, size, total int64, n, i int, offset, docSize int64) float64 {
	frac := 0.0
	if docSize > 0 {
		frac = float64(offset) / float64(docSize)
	}
	if total <= 0 {
		// No sizes recorded: weight every spine item equally.
		return (float64(i) + frac) / float64(n)
	}
	p := (float64(before) + frac*float64(size)) / float64(total)
	return min(max(p, 0), 1)
}

// foldString is the comparison form of a string: NFC, then lower case.
func foldString(s string) string {
	return strings.ToLower(norm.NFC.String(s))
}

// foldRunes folds text as foldString does and maps each byte of the result
// back to the source runes it came from: starts[i] is the first source rune
// of the normalisation segment byte i belongs to, ends[i] one past its last.
// Folding can change length (NFC composes, some lower cases are longer), so
// offsets in the folded string are not offsets in the text.
func foldRunes(text []rune) (folded string, starts, ends []int) {
	s := string(text)
	// byteRune[b] is the rune index of byte offset b in s.
	byteRune := make([]int, len(s)+1)
	ri := 0
	for b := range s {
		byteRune[b] = ri
		ri++
	}
	for b := 1; b < len(s); b++ {
		if !utf8.RuneStart(s[b]) {
			byteRune[b] = byteRune[b-1]
		}
	}
	byteRune[len(s)] = ri

	var sb strings.Builder
	var it norm.Iter
	it.InitString(norm.NFC, s)
	for !it.Done() {
		p := it.Pos()
		seg := strings.ToLower(string(it.Next()))
		rs, re := byteRune[p], byteRune[it.Pos()]
		for range len(seg) {
			starts = append(starts, rs)
			ends = append(ends, re)
		}
		sb.WriteString(seg)
	}
	return sb.String(), starts, ends
}

// snippet cuts about snippetContext runes either side of text[ms:me],
// trimmed to whole words, and reports the match's span in UTF-16 units.
func snippet(text []rune, ms, me int) (string, int, int) {
	s := max(0, ms-snippetContext)
	if s > 0 {
		for k := s; k < ms; k++ {
			if text[k] == ' ' {
				s = k + 1
				break
			}
		}
	}
	e := min(len(text), me+snippetContext)
	if e < len(text) {
		for k := e; k > me; k-- {
			if text[k] == ' ' {
				e = k
				break
			}
		}
	}
	var prefix, suffix string
	if s > 0 {
		prefix = "…"
	}
	if e < len(text) {
		suffix = "…"
	}
	head := prefix + string(text[s:ms])
	match := string(text[ms:me])
	start := utf16Len(head)
	return head + match + string(text[me:e]) + suffix, start, start + utf16Len(match)
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}
