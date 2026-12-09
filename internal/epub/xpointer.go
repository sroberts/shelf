package epub

import (
	"errors"
	"strconv"
	"strings"
)

// XPathStep is one element step of an XPointer: the element's local name and
// its 1-based position among its parent's element children of that name.
type XPathStep struct {
	Name  string
	Index int
}

// XPointer is a position in the KOReader (CREngine) form the KOReader sync
// protocol carries, e.g.
//
//	/body/DocFragment[3]/body/div[2]/p[17]/text().42
type XPointer struct {
	Spine int         // 0-based spine index; DocFragment[Spine+1]
	Steps []XPathStep // element path from the spine document's <body>
	// HasText marks a pointer into a text node: TextIndex (1-based) among the
	// last element's text-node children, Offset characters into it.
	HasText   bool
	TextIndex int
	Offset    int
}

// ErrBadXPointer is a string that is not an XPointer of the KOReader form.
var ErrBadXPointer = errors.New("epub: malformed xpointer")

// String formats the pointer. These are the rules a JavaScript mirror must
// follow to produce the same string for the same DOM node:
//
//  1. Start with "/body/DocFragment[" + (spine index + 1) + "]/body".
//  2. For each element from the spine document's <body> (exclusive) down to
//     the target element, append "/" + name + "[" + k + "]", where name is
//     the element's local name lowercased with any namespace prefix dropped,
//     and k is its 1-based position among its parent's element children
//     whose lowercased local name is the same. Text, comment and processing
//     instruction nodes are not counted. Every element counts, including
//     script, style and empty ones like <a id="x"/>. The index is always
//     written, even when it is 1 and the element has no same-name siblings.
//  3. For a text position, append "/text()", then "[" + k + "]" only when
//     the text node is not its parent's first text-node child (k 1-based,
//     counting every text node, whitespace-only included), then "." and the
//     offset: Unicode code points (not UTF-16 units) from the start of the
//     text node's data, entities already decoded, whitespace not collapsed.
func (x XPointer) String() string {
	var b strings.Builder
	b.WriteString("/body/DocFragment[")
	b.WriteString(strconv.Itoa(x.Spine + 1))
	b.WriteString("]/body")
	for _, s := range x.Steps {
		b.WriteByte('/')
		b.WriteString(s.Name)
		b.WriteByte('[')
		b.WriteString(strconv.Itoa(s.Index))
		b.WriteByte(']')
	}
	if x.HasText {
		b.WriteString("/text()")
		if x.TextIndex > 1 {
			b.WriteByte('[')
			b.WriteString(strconv.Itoa(x.TextIndex))
			b.WriteByte(']')
		}
		b.WriteByte('.')
		b.WriteString(strconv.Itoa(x.Offset))
	}
	return b.String()
}

// ParseXPointer reads a KOReader XPointer. It accepts what CREngine writes
// as well as what String writes: steps with or without "[k]" (an absent
// index means 1), "text()" with or without an index, and a trailing ".n"
// on an element step, which CREngine uses for a position between children
// and which is dropped here. A pointer with no "/body" after the
// DocFragment is accepted too.
func ParseXPointer(s string) (XPointer, error) {
	var x XPointer
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), "/body/DocFragment")
	if !ok {
		return x, ErrBadXPointer
	}
	segs := strings.Split(rest, "/")
	// segs[0] is "[N]" (or "" when the fragment carries no index).
	n, ok := parseIndex(segs[0])
	if !ok {
		return x, ErrBadXPointer
	}
	x.Spine = n - 1
	segs = segs[1:]
	if len(segs) > 0 {
		if name, _, _, ok := parseStep(segs[0]); ok && name == "body" {
			segs = segs[1:]
		}
	}
	for i, seg := range segs {
		last := i == len(segs)-1
		if last && strings.HasPrefix(seg, "text()") {
			idxPart, off, hasOff := strings.Cut(seg[len("text()"):], ".")
			k, ok := parseIndex(idxPart)
			if !ok {
				return XPointer{}, ErrBadXPointer
			}
			x.HasText, x.TextIndex = true, k
			if hasOff {
				o, err := strconv.Atoi(off)
				if err != nil || o < 0 {
					return XPointer{}, ErrBadXPointer
				}
				x.Offset = o
			}
			break
		}
		name, k, hasOff, ok := parseStep(seg)
		if !ok || (hasOff && !last) {
			return XPointer{}, ErrBadXPointer
		}
		x.Steps = append(x.Steps, XPathStep{Name: strings.ToLower(name), Index: k})
	}
	return x, nil
}

// parseStep reads "name", "name[k]", optionally followed by ".n".
func parseStep(seg string) (name string, k int, hasOff, ok bool) {
	if i := strings.LastIndexByte(seg, '.'); i >= 0 && i > strings.LastIndexByte(seg, ']') {
		if _, err := strconv.Atoi(seg[i+1:]); err != nil {
			return "", 0, false, false
		}
		seg, hasOff = seg[:i], true
	}
	name = seg
	idx := ""
	if i := strings.IndexByte(seg, '['); i >= 0 {
		name, idx = seg[:i], seg[i:]
	}
	if name == "" || strings.ContainsAny(name, "[]()") {
		return "", 0, false, false
	}
	k, ok = parseIndex(idx)
	return name, k, hasOff, ok
}

// parseIndex reads "" (meaning 1) or "[k]" with k >= 1.
func parseIndex(s string) (int, bool) {
	if s == "" {
		return 1, true
	}
	if len(s) < 3 || s[0] != '[' || s[len(s)-1] != ']' {
		return 0, false
	}
	k, err := strconv.Atoi(s[1 : len(s)-1])
	if err != nil || k < 1 {
		return 0, false
	}
	return k, true
}
