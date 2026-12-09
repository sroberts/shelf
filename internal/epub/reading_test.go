package epub

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// readingOPF declares a nav, an NCX, three content documents (one non-linear),
// an itemref to a missing manifest item, and a stylesheet.
const readingOPF = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Reading</dc:title><dc:identifier id="id">x</dc:identifier>
  </metadata>
  <manifest>
    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="c1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="c2" href="text/ch2.xhtml" media-type="application/xhtml+xml"/>
    <item id="notes" href="text/notes.xhtml" media-type="application/xhtml+xml"/>
    <item id="css" href="style.css" media-type="text/css"/>
    <item id="big" href="big.bin" media-type="application/octet-stream"/>
  </manifest>
  <spine toc="ncx">
    <itemref idref="c1"/>
    <itemref idref="ghost"/>
    <itemref idref="notes" linear="no"/>
    <itemref idref="c2"/>
  </spine>
</package>`

const readingNav = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<head><title>Contents</title></head>
<body>
  <nav epub:type="landmarks"><ol><li><a href="text/ch1.xhtml">Begin</a></li></ol></nav>
  <nav epub:type="toc"><h1>Contents</h1>
    <ol>
      <li><a href="text/ch1.xhtml">Chapter
          <em>One</em></a></li>
      <li><span>Part Two</span>
        <ol>
          <li><a href="text/ch2.xhtml#s1">Section 2.1</a></li>
          <li><a href="text/ch2.xhtml#s%202">Section 2.2</a></li>
        </ol>
      </li>
      <li><a href="http://example.com/">External</a></li>
    </ol>
  </nav>
</body></html>`

const readingNCX = `<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap>
    <navPoint id="p1"><navLabel><text>NCX One</text></navLabel><content src="text/ch1.xhtml"/>
      <navPoint id="p1a"><navLabel><text>NCX One A</text></navLabel><content src="text/ch1.xhtml#a"/></navPoint>
    </navPoint>
    <navPoint id="p2"><navLabel><text>NCX Two</text></navLabel><content src="text/ch2.xhtml"/></navPoint>
  </navMap>
</ncx>`

const readingCh1 = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>One</title><style>p { color: red }</style></head>
<body>
  <h1>Chapter&nbsp;One</h1>
  <p>The quick brown fox.</p>
  <p>Foo <em>bar</em></p>
</body></html>`

// readingCh2 is the structure test: nested divs, same-tag siblings, a
// self-closing anchor, entities, a script, and text around a nested block.
const readingCh2 = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Two</title></head>
<body>
  <div><p>first div</p></div>
  <div>
    <a id="x"/>
    <p>one</p>
    <script>var p = "<p>not text</p>";</script>
    <p>two &amp; &#8220;quoted&#8221;</p>
    <p>three <a id="y"/>has <b>bold</b> words</p>
    <div>lead <p>inner</p> tail</div>
  </div>
  <p>Mixed CASE Needle here.</p>
</body></html>`

const readingNotes = `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Notes</title></head><body><p>A note about the needle.</p></body></html>`

func readingBook(t *testing.T, nav string) *File {
	t.Helper()
	b := newBuilder().
		addString(containerPath, containerXML).
		addString("OEBPS/content.opf", readingOPF).
		addString("OEBPS/toc.ncx", readingNCX).
		addString("OEBPS/text/ch1.xhtml", readingCh1).
		addString("OEBPS/text/ch2.xhtml", readingCh2).
		addString("OEBPS/text/notes.xhtml", readingNotes).
		addString("OEBPS/style.css", "p{}").
		addString("OEBPS/secret.txt", "undeclared").
		add("OEBPS/big.bin", bytes.Repeat([]byte{0}, MaxResourceSize+1))
	if nav != "" {
		b.addString("OEBPS/nav.xhtml", nav)
	}
	data := b.bytes(t)
	f, err := OpenReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSpineOrderAndLinear(t *testing.T) {
	f := readingBook(t, readingNav)
	got := f.Spine()
	var paths []string
	var linear []bool
	for _, s := range got {
		paths = append(paths, s.Path)
		linear = append(linear, s.Linear)
		if s.Size <= 0 || s.MediaType != "application/xhtml+xml" {
			t.Errorf("%s: size %d, type %q", s.Path, s.Size, s.MediaType)
		}
	}
	wantPaths := []string{"OEBPS/text/ch1.xhtml", "OEBPS/text/notes.xhtml", "OEBPS/text/ch2.xhtml"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Errorf("spine = %v, want %v (the ghost itemref skipped)", paths, wantPaths)
	}
	if !reflect.DeepEqual(linear, []bool{true, false, true}) {
		t.Errorf("linear = %v", linear)
	}
}

func titles(es []TOCEntry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Title)
	}
	return out
}

func TestTOCFromNav(t *testing.T) {
	toc := readingBook(t, readingNav).TOC()
	// The landmarks nav is ignored; the external link has no path but keeps
	// its title.
	if got := titles(toc); !reflect.DeepEqual(got, []string{"Chapter One", "Part Two", "External"}) {
		t.Fatalf("top level = %q", got)
	}
	if toc[0].Path != "OEBPS/text/ch1.xhtml" || toc[0].Fragment != "" {
		t.Errorf("chapter one = %+v", toc[0])
	}
	if toc[1].Path != "" || len(toc[1].Children) != 2 {
		t.Fatalf("part two = %+v", toc[1])
	}
	want := TOCEntry{Title: "Section 2.2", Path: "OEBPS/text/ch2.xhtml", Fragment: "s 2"}
	if got := toc[1].Children[1]; !reflect.DeepEqual(got, want) {
		t.Errorf("nested = %+v, want %+v", got, want)
	}
	if toc[2].Path != "" {
		t.Errorf("external link resolved to %q", toc[2].Path)
	}
}

func TestTOCFromNCX(t *testing.T) {
	toc := readingBook(t, "").TOC() // nav declared but missing from the archive
	if got := titles(toc); !reflect.DeepEqual(got, []string{"NCX One", "NCX Two"}) {
		t.Fatalf("top level = %q", got)
	}
	if len(toc[0].Children) != 1 || toc[0].Children[0].Fragment != "a" ||
		toc[0].Children[0].Path != "OEBPS/text/ch1.xhtml" {
		t.Errorf("nested = %+v", toc[0].Children)
	}
}

func TestBrokenNavFallsBackToNCX(t *testing.T) {
	for name, nav := range map[string]string{
		"no toc nav": `<html><body><nav epub:type="landmarks"><ol><li><a href="x">X</a></li></ol></nav></body></html>`,
		"garbage":    "\x00\x01<<<>>>&&&",
		"empty list": `<html><body><nav epub:type="toc"><ol></ol></nav></body></html>`,
	} {
		toc := readingBook(t, nav).TOC()
		if got := titles(toc); !reflect.DeepEqual(got, []string{"NCX One", "NCX Two"}) {
			t.Errorf("%s: toc = %q", name, got)
		}
	}
}

func TestTOCTruncatedNavKeepsWhatParsed(t *testing.T) {
	nav := `<html><body><nav epub:type="toc"><ol><li><a href="text/ch1.xhtml">One</a></li><li><a href="text/ch2.xhtml">Two`
	if got := titles(readingBook(t, nav).TOC()); !reflect.DeepEqual(got, []string{"One", "Two"}) {
		t.Errorf("toc = %q", got)
	}
}

func TestTOCDepthIsBounded(t *testing.T) {
	const n = 5000
	var b strings.Builder
	b.WriteString(`<html><body><nav epub:type="toc"><ol>`)
	for i := range n {
		fmt.Fprintf(&b, `<li><a href="text/ch1.xhtml">L%d</a><ol>`, i)
	}
	for range n {
		b.WriteString(`</ol></li>`)
	}
	b.WriteString(`</ol><li><a href="text/ch2.xhtml">After</a></li></nav></body></html>`)
	toc := readingBook(t, b.String()).TOC()
	depth := 0
	for es := toc; len(es) > 0; es = es[0].Children {
		depth++
	}
	if depth != maxTOCDepth {
		t.Errorf("depth = %d, want %d", depth, maxTOCDepth)
	}
	// The entries dropped below the cap still close in step, so what follows
	// the deep list lands at the top level where it belongs.
	if got := titles(toc); !reflect.DeepEqual(got, []string{"L0", "After"}) {
		t.Errorf("top level = %q", got)
	}
}

func TestExtractionDepthIsBounded(t *testing.T) {
	// Unclosed inline elements: each one used to copy its whole path, so
	// memory grew with the square of the nesting.
	doc := `<html><body><p>Before.</p>` + strings.Repeat("<i>", 200000) + `deep</body></html>`
	d := extractText([]byte(doc))
	if len(d.blocks) == 0 || string(d.blocks[0].text) != "Before." {
		t.Fatalf("blocks = %+v", d.blocks)
	}
}

func TestEntryLookupMatchesEqualFold(t *testing.T) {
	for _, tc := range [][2]string{{"OEBPS/Text/A.xhtml", "oebps/text/a.xhtml"}, {"K.css", "K.css"}, {"ſ.x", "S.X"}} {
		if foldKey(tc[0]) != foldKey(tc[1]) || !strings.EqualFold(tc[0], tc[1]) {
			t.Errorf("%q and %q fold differently", tc[0], tc[1])
		}
	}
	if foldKey("a.xhtml") == foldKey("b.xhtml") {
		t.Error("distinct names share a key")
	}
	f := readingBook(t, readingNav)
	if f.entry("oebps/STYLE.css") == nil || f.entry("./OEBPS/style.css") == nil || f.entry("OEBPS/missing.css") != nil {
		t.Error("entry lookup")
	}
}

func TestResource(t *testing.T) {
	f := readingBook(t, readingNav)
	data, mt, err := f.Resource("OEBPS/style.css")
	if err != nil || string(data) != "p{}" || mt != "text/css" {
		t.Fatalf("style.css = %q, %q, %v", data, mt, err)
	}
	if _, _, err := f.Resource("/OEBPS/./text/../style.css"); err != nil {
		t.Errorf("cleaned path refused: %v", err)
	}
	for _, p := range []string{
		"OEBPS/secret.txt",           // in the archive, not the manifest
		"OEBPS/content.opf",          // the package document
		"META-INF/container.xml",     // the container
		"../OEBPS/style.css",         // traversal
		"OEBPS/../../etc/passwd",     // traversal after cleaning
		"OEBPS\\style.css",           // not a zip path separator
		"",                           // nothing
		"OEBPS/text/missing.xhtml",   // neither
		"meta-inf/../OEBPS/nope.css", // undeclared after cleaning
	} {
		if _, _, err := f.Resource(p); !errors.Is(err, ErrResourceNotFound) {
			t.Errorf("Resource(%q) = %v, want ErrResourceNotFound", p, err)
		}
	}
	if _, _, err := f.Resource("OEBPS/big.bin"); !errors.Is(err, ErrResourceTooLarge) {
		t.Errorf("oversized: %v", err)
	}
}

func TestBlocksXPointers(t *testing.T) {
	f := readingBook(t, readingNav)
	got, err := f.Blocks(2) // ch2, DocFragment[3]
	if err != nil {
		t.Fatal(err)
	}
	want := []Block{
		{"/body/DocFragment[3]/body/div[1]/p[1]", "first div"},
		{"/body/DocFragment[3]/body/div[2]/p[1]", "one"},
		{"/body/DocFragment[3]/body/div[2]/p[2]", "two & “quoted”"},
		{"/body/DocFragment[3]/body/div[2]/p[3]", "three has bold words"},
		{"/body/DocFragment[3]/body/div[2]/div[1]", "lead"},
		{"/body/DocFragment[3]/body/div[2]/div[1]/p[1]", "inner"},
		{"/body/DocFragment[3]/body/div[2]/div[1]", "tail"},
		{"/body/DocFragment[3]/body/p[1]", "Mixed CASE Needle here."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("blocks:\n got %q\nwant %q", got, want)
	}

	if _, err := f.Blocks(3); err == nil {
		t.Error("out-of-range spine index accepted")
	}
}

func TestBlocksSameTagSiblings(t *testing.T) {
	doc := `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>a</p><div><p>b</p></div>` +
		`<div><h2>h</h2><p>1</p><p>2</p><x:p xmlns:x="urn:x">3</x:p></div></body></html>`
	var ptrs []string
	for _, b := range extractText([]byte(doc)).blocks {
		ptrs = append(ptrs, XPointer{Spine: 1, Steps: b.steps}.String())
	}
	// The prefixed x:p counts as a third p: comparison is by local name.
	want := []string{
		"/body/DocFragment[2]/body/p[1]",
		"/body/DocFragment[2]/body/div[1]/p[1]",
		"/body/DocFragment[2]/body/div[2]/h2[1]",
		"/body/DocFragment[2]/body/div[2]/p[1]",
		"/body/DocFragment[2]/body/div[2]/p[2]",
		"/body/DocFragment[2]/body/div[2]/p[3]",
	}
	if !reflect.DeepEqual(ptrs, want) {
		t.Errorf("pointers:\n got %q\nwant %q", ptrs, want)
	}
}

func TestBlocksDamagedDocumentKeepsWhatParsed(t *testing.T) {
	doc := `<html><body><p>kept</p><p>also &bogus; kept</p></div></div><p>maybe`
	var texts []string
	for _, b := range extractText([]byte(doc)).blocks {
		texts = append(texts, string(b.text))
	}
	if len(texts) < 1 || texts[0] != "kept" {
		t.Errorf("texts = %q", texts)
	}
}

func TestSearch(t *testing.T) {
	f := readingBook(t, readingNav)

	hits, err := f.Search("FOO   bar", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("hits = %+v", hits)
	}
	h := hits[0]
	// "Foo " is the paragraph's only text node, so the pointer is exact.
	if h.SpineIndex != 0 || h.XPointer != "/body/DocFragment[1]/body/p[2]/text().0" {
		t.Errorf("hit = %+v", h)
	}
	if got := h.Snippet[h.MatchStart:h.MatchEnd]; got != "Foo bar" {
		t.Errorf("snippet match = %q in %q", got, h.Snippet)
	}

	// Case-insensitive, in reading order, across linear and non-linear items.
	hits, _ = f.Search("needle", 10)
	if len(hits) != 2 || hits[0].SpineIndex != 1 || hits[1].SpineIndex != 2 {
		t.Fatalf("needle hits = %+v", hits)
	}
	if hits[1].XPointer != "/body/DocFragment[3]/body/p[1]/text().11" {
		t.Errorf("needle pointer = %q", hits[1].XPointer)
	}

	// A paragraph with two text nodes points at the block, not into a node.
	hits, _ = f.Search("words", 10)
	if len(hits) != 1 || hits[0].XPointer != "/body/DocFragment[3]/body/div[2]/p[3]" {
		t.Errorf("words hits = %+v", hits)
	}

	if hits, _ := f.Search("not text", 10); len(hits) != 0 {
		t.Errorf("script text matched: %+v", hits)
	}
	if hits, _ := f.Search("   ", 10); hits != nil {
		t.Errorf("blank query matched: %+v", hits)
	}
}

func TestSearchLimitAndPercentages(t *testing.T) {
	var body strings.Builder
	for range 40 {
		body.WriteString("<p>echo echo</p>")
	}
	doc := `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>e</title></head><body>` + body.String() + `</body></html>`
	opf := strings.Replace(readingOPF, `<itemref idref="ghost"/>`, "", 1)
	b := newBuilder().
		addString(containerPath, containerXML).
		addString("OEBPS/content.opf", opf).
		addString("OEBPS/text/ch1.xhtml", doc).
		addString("OEBPS/text/notes.xhtml", doc).
		addString("OEBPS/text/ch2.xhtml", doc)
	data := b.bytes(t)
	f, err := OpenReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}

	hits, _ := f.Search("echo", 7)
	if len(hits) != 7 {
		t.Errorf("limit 7 gave %d hits", len(hits))
	}
	hits, _ = f.Search("echo", 1000)
	if len(hits) != 240 {
		t.Fatalf("got %d hits, want 240", len(hits))
	}
	prev := -1.0
	for i, h := range hits {
		if h.Percentage < prev || h.Percentage < 0 || h.Percentage > 1 {
			t.Fatalf("hit %d percentage %v after %v", i, h.Percentage, prev)
		}
		prev = h.Percentage
	}
	if hits[0].Percentage > 0.05 || hits[len(hits)-1].Percentage < 0.9 {
		t.Errorf("percentages span %v..%v", hits[0].Percentage, hits[len(hits)-1].Percentage)
	}
}

func TestSearchUnicodeFolding(t *testing.T) {
	// The text spells é decomposed (e + combining acute); the query composed
	// and in upper case.
	doc := "<html><body><p>Un café noir, s’il vous plaît.</p></body></html>"
	d := extractText([]byte(doc))
	if len(d.blocks) != 1 {
		t.Fatal("no block")
	}
	folded, starts, ends := foldRunes(d.blocks[0].text)
	q := foldString("CAFÉ NOIR")
	j := strings.Index(folded, q)
	if j < 0 {
		t.Fatalf("%q not found in %q", q, folded)
	}
	ms, me := starts[j], ends[j+len(q)-1]
	if got := string(d.blocks[0].text[ms:me]); got != "café noir" {
		t.Errorf("match = %q", got)
	}
}

func TestSnippetTrimsToWords(t *testing.T) {
	text := []rune(strings.Repeat("lorem ipsum ", 20) + "TARGET" + strings.Repeat(" dolor sit", 20))
	ms := strings.Index(string(text), "TARGET")
	s, a, b := snippet(text, ms, ms+6)
	if !strings.HasPrefix(s, "…lorem") && !strings.HasPrefix(s, "…ipsum") {
		t.Errorf("snippet does not start on a word: %q", s)
	}
	if !strings.HasSuffix(s, "dolor…") && !strings.HasSuffix(s, "sit…") {
		t.Errorf("snippet does not end on a word: %q", s)
	}
	// "…" is one UTF-16 unit; the match offsets count it once.
	if r := []rune(s); string(r[a:b]) != "TARGET" {
		t.Errorf("offsets %d..%d select %q", a, b, string(r[a:b]))
	}
}

func TestXPointerRoundTrip(t *testing.T) {
	for in, want := range map[string]string{
		"/body/DocFragment[3]/body/div[2]/p[17]/text().42": "/body/DocFragment[3]/body/div[2]/p[17]/text().42",
		"/body/DocFragment[3]/body/div/p[17]/text().42":    "/body/DocFragment[3]/body/div[1]/p[17]/text().42",
		"/body/DocFragment[1]/body/p[2]/text()[2].5":       "/body/DocFragment[1]/body/p[2]/text()[2].5",
		"/body/DocFragment[5]/body/div[3]/img.0":           "/body/DocFragment[5]/body/div[3]/img[1]",
		"/body/DocFragment[2]/body":                        "/body/DocFragment[2]/body",
		"/body/DocFragment[2]/body/P[4]":                   "/body/DocFragment[2]/body/p[4]",
	} {
		x, err := ParseXPointer(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got := x.String(); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
	for _, bad := range []string{
		"", "/body/p[1]", "/body/DocFragment[0]/body", "/body/DocFragment[x]/body",
		"/body/DocFragment[1]/body/p[0]", "/body/DocFragment[1]/body/text().1/p",
		"/body/DocFragment[1]/body/p.1/em", "/body/DocFragment[1]/body/text().-1",
	} {
		if _, err := ParseXPointer(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// FuzzExtractText holds extraction to never panicking on hostile markup, and
// every pointer it would hand out to parsing back.
func FuzzExtractText(f *testing.F) {
	f.Add(readingCh2)
	f.Add(`<html><body><p>a<!--c-->b<br>c</p></div><p>&bogus;`)
	f.Add("<body>\x00<p>\xff\xfe</p>")
	f.Fuzz(func(t *testing.T, doc string) {
		d := extractText([]byte(doc))
		for _, b := range d.blocks {
			for r := range b.text {
				if _, err := ParseXPointer(d.pointer(b, r)); err != nil {
					t.Fatalf("pointer does not parse: %v", err)
				}
			}
		}
	})
}

// The match is found in whitespace-collapsed text, so an end computed as the
// start plus the match's length would stop short of a source line break. The
// end pointer comes from the source offsets instead.
func TestSearchEndPointerSpansCollapsedWhitespace(t *testing.T) {
	d := extractText([]byte("<html><body><p>The quick\n      brown fox.</p><p>Foo <em>bar</em></p></body></html>"))
	d.spine = 0
	b := d.blocks[0]
	folded, starts, ends := foldRunes(b.text)
	j := strings.Index(folded, "quick brown")
	ms, me := starts[j], ends[j+len("quick brown")-1]
	if got := d.pointer(b, ms); got != "/body/DocFragment[1]/body/p[1]/text().4" {
		t.Errorf("start = %q", got)
	}
	// "The quick\n      brown": 'n' of brown is source offset 20.
	if got := d.endPointer(b, ms, me); got != "/body/DocFragment[1]/body/p[1]/text().21" {
		t.Errorf("end = %q, want offset 21", got)
	}
	// A match running into another text node has no exact end.
	b = d.blocks[1]
	if got := d.endPointer(b, 0, len(b.text)); got != "" {
		t.Errorf("end across nodes = %q, want empty", got)
	}
}
