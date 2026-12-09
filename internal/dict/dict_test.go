package dict

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// testdata/wordnet is a hand-made WNDB database, generated with real byte
// offsets and the same licence-header lines a release opens with, so the
// search has to step over them exactly as it does on the real files.
const fixture = "testdata/wordnet"

func openFixture(t *testing.T) *Dict {
	t.Helper()
	d, err := Open(fixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestOpenMissingIsNotInstalled(t *testing.T) {
	_, err := Open(t.TempDir())
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Open(empty) = %v, want ErrNotInstalled", err)
	}

	// One file short is not installed either: a half-copied directory must
	// not open and then fail on the first adverb.
	dir := t.TempDir()
	for _, n := range requiredFiles() {
		if n == "adv.exc" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(fixture, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(dir); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Open(no adv.exc) = %v, want ErrNotInstalled", err)
	}
}

// The binary search must find the first and last lemmas, where an off-by-one
// in the boundary handling shows, and miss cleanly before, between and after.
func TestSearchEdges(t *testing.T) {
	f, err := openSorted(filepath.Join(fixture, "index.noun"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	for _, w := range []string{"aardvark", "adult_male", "dog", "dog-iron", "zebra", "tally"} {
		lines, err := f.lookup(w)
		if err != nil {
			t.Fatal(err)
		}
		if len(lines) != 1 || !strings.HasPrefix(string(lines[0]), w+" n ") {
			t.Errorf("lookup(%q) = %q, want its index line", w, lines)
		}
	}
	// "do" sorts between "canis..." and "dog"; "zzz" past the last line; "a"
	// before the first.
	for _, w := range []string{"cat", "do", "dogs", "a", "aaa", "zzz", "zebras"} {
		lines, err := f.lookup(w)
		if err != nil {
			t.Fatal(err)
		}
		if len(lines) != 0 {
			t.Errorf("lookup(%q) = %q, want nothing", w, lines)
		}
	}
}

// A file with no trailing newline still has a last line.
func TestSearchNoTrailingNewline(t *testing.T) {
	p := filepath.Join(t.TempDir(), "index.x")
	if err := os.WriteFile(p, []byte("alpha 1\nbeta 2\ngamma 3"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := openSorted(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, w := range []string{"alpha", "beta", "gamma"} {
		if lines, _ := f.lookup(w); len(lines) != 1 {
			t.Errorf("lookup(%q) = %q", w, lines)
		}
	}
}

// Exception files repeat a key, once per base form; all of them are wanted.
func TestSearchRepeatedKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "noun.exc")
	body := "abaci abacus\naxes ax\naxes axis\naxes axe\nbases basis\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := openSorted(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lines, err := f.lookup("axes")
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 {
		t.Fatalf("lookup(axes) = %q, want all three lines", lines)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Dog":           "dog",
		"  dog!  ":      "dog",
		"“Dog,”":        "dog",
		"Ice  Cream":    "ice_cream",
		"ice cream.":    "ice_cream",
		"o’clock":       "o'clock",
		"dog-iron":      "dog-iron",
		"...":           "",
		"café":         "café", // NFD from a Mac becomes NFC
		"\tRun away\n ": "run_away",
	} {
		if got := normalize(in); got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMorphy(t *testing.T) {
	d := openFixture(t)
	tests := []struct {
		word string
		pos  POS
		want []string
	}{
		{"geese", Noun, []string{"goose"}},     // exception list
		{"ran", Verb, []string{"run"}},         // exception list
		{"corpora", Noun, nil},                 // exception whose base is not in the index
		{"dogs", Noun, []string{"dog"}},        // s → ""
		{"boxes", Noun, []string{"box"}},       // xes → x
		{"boxes", Verb, []string{"box"}},       // es → ""
		{"churches", Noun, []string{"church"}}, // ches → ch
		{"men", Noun, []string{"man"}},         // men → man
		{"glass", Noun, []string{"glass"}},     // ss is not a plural
		{"tries", Verb, []string{"try"}},       // ies → y
		{"walked", Verb, []string{"walk"}},     // ed → ""
		{"making", Verb, []string{"make"}},     // ing → e
		{"walking", Verb, []string{"walk"}},    // ing → ""
		{"quicker", Adjective, []string{"quick"}},
		{"quickest", Adjective, []string{"quick"}},
		{"better", Adjective, []string{"good"}},
		{"better", Adverb, []string{"well"}},
		{"ice_creams", Noun, []string{"ice_cream"}}, // a noun phrase inflects last
		{"ran_away", Verb, []string{"run_away"}},    // a phrasal verb inflects first
		{"running_away", Verb, nil},                 // "runn"/"runne" are not verbs
		{"dog", Noun, []string{"dog"}},
	}
	for _, tt := range tests {
		var p part
		for _, pp := range d.parts {
			if pp.pos == tt.pos {
				p = pp
			}
		}
		bases, err := d.morphy(p, tt.word)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, b := range bases {
			got = append(got, b.lemma)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("morphy(%q, %s) = %q, want %q", tt.word, tt.pos, got, tt.want)
		}
	}
}

func TestLookup(t *testing.T) {
	d := openFixture(t)

	res, err := d.Lookup("Dogs,")
	if err != nil {
		t.Fatal(err)
	}
	want := Result{
		Query: "Dogs,",
		Word:  "dogs",
		Bases: []string{"dog"},
		Entries: []Entry{{
			POS:   Noun,
			Lemma: "dog",
			Total: 2,
			Senses: []Sense{
				{
					Definition: "a member of the genus Canis",
					// A semicolon inside an example does not split it.
					Examples: []string{"the dog barked all night", "she walked the dog; then fed it"},
					Synonyms: []string{"domestic dog", "Canis familiaris"},
				},
				{
					Definition: "metal supports for logs in a fireplace",
					Synonyms:   []string{"andiron", "firedog", "dog-iron"},
				},
			},
		}},
	}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("Lookup(Dogs,) =\n%+v\nwant\n%+v", res, want)
	}
}

func TestLookupAcrossPartsOfSpeech(t *testing.T) {
	d := openFixture(t)

	res, err := d.Lookup("better")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range res.Entries {
		got = append(got, string(e.POS)+":"+e.Lemma)
	}
	if want := []string{"adjective:good", "adverb:well"}; !reflect.DeepEqual(got, want) {
		t.Errorf("better: %q, want %q", got, want)
	}
	if want := []string{"good", "well"}; !reflect.DeepEqual(res.Bases, want) {
		t.Errorf("better bases: %q, want %q", res.Bases, want)
	}

	res, err = d.Lookup("boxes")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 2 || res.Entries[0].POS != Noun || res.Entries[1].POS != Verb {
		t.Errorf("boxes: %+v, want noun then verb", res.Entries)
	}
}

func TestLookupCollocationAndExamples(t *testing.T) {
	d := openFixture(t)
	res, err := d.Lookup("Ice cream")
	if err != nil {
		t.Fatal(err)
	}
	if res.Word != "ice cream" || len(res.Entries) != 1 {
		t.Fatalf("Ice cream: %+v", res)
	}
	s := res.Entries[0].Senses[0]
	if s.Definition != "frozen dessert containing cream and sugar" ||
		!reflect.DeepEqual(s.Examples, []string{"ice cream in a cone", "two scoops of ice cream"}) ||
		!reflect.DeepEqual(s.Synonyms, []string{"icecream"}) {
		t.Errorf("ice cream sense: %+v", s)
	}
	if res.Entries[0].Lemma != "ice cream" {
		t.Errorf("lemma %q, want spaces", res.Entries[0].Lemma)
	}
}

func TestLookupStripsAdjectiveMarkers(t *testing.T) {
	d := openFixture(t)
	res, err := d.Lookup("abounding")
	if err != nil {
		t.Fatal(err)
	}
	s := res.Entries[0].Senses[0]
	if !reflect.DeepEqual(s.Synonyms, []string{"galore"}) {
		t.Errorf("synonyms %q, want the (ip) marker gone", s.Synonyms)
	}
	if !reflect.DeepEqual(s.Examples, []string{"whiskey galore"}) {
		t.Errorf("examples %q", s.Examples)
	}
}

func TestLookupPossessive(t *testing.T) {
	d := openFixture(t)
	for _, w := range []string{"zebra's", "zebra’s", "Geese's"} {
		res, err := d.Lookup(w)
		if err != nil {
			t.Errorf("Lookup(%q): %v", w, err)
			continue
		}
		if len(res.Bases) != 1 {
			t.Errorf("Lookup(%q) bases %q", w, res.Bases)
		}
	}
}

func TestLookupNotFound(t *testing.T) {
	d := openFixture(t)
	for _, w := range []string{"cat", "aaa", "zzz", "", "!!", "running away"} {
		if _, err := d.Lookup(w); !errors.Is(err, ErrNotFound) {
			t.Errorf("Lookup(%q) = %v, want ErrNotFound", w, err)
		}
	}
}

func TestLookupCapsSenses(t *testing.T) {
	dir := t.TempDir()
	for _, n := range requiredFiles() {
		b, err := os.ReadFile(filepath.Join(fixture, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Point "zebra" at the same synset MaxSenses+2 times.
	idx := filepath.Join(dir, "index.noun")
	b, _ := os.ReadFile(idx)
	n := MaxSenses + 2
	line := "zebra n " + strconv.Itoa(n) + " 1 @ " + strconv.Itoa(n) + " 0" + strings.Repeat(" 00001041", n) + "  \n"
	s := string(b)
	i := strings.Index(s, "zebra n")
	if err := os.WriteFile(idx, []byte(s[:i]+line), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	res, err := d.Lookup("zebra")
	if err != nil {
		t.Fatal(err)
	}
	if e := res.Entries[0]; len(e.Senses) != MaxSenses || e.Total != n {
		t.Errorf("senses %d total %d, want %d of %d", len(e.Senses), e.Total, MaxSenses, n)
	}
}

// An index from one release with data from another would read a definition
// from the middle of an unrelated line; the offset check refuses instead.
func TestLookupRejectsMismatchedData(t *testing.T) {
	dir := t.TempDir()
	for _, n := range requiredFiles() {
		b, _ := os.ReadFile(filepath.Join(fixture, n))
		if n == "data.noun" {
			b = append([]byte("x"), b...)
		}
		os.WriteFile(filepath.Join(dir, n), b, 0o644)
	}
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Lookup("zebra"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Lookup on shifted data = %v, want a corruption error", err)
	}
}

func TestLookupConcurrent(t *testing.T) {
	d := openFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, w := range []string{"geese", "ran", "ice cream", "zebra", "better"} {
				if _, err := d.Lookup(w); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestSplitGloss(t *testing.T) {
	tests := []struct {
		in       string
		def      string
		examples []string
	}{
		{`a plain definition`, "a plain definition", nil},
		{`first; second part`, "first; second part", nil},
		{`the letter "a" in English`, `the letter "a" in English`, nil},
		{`to exist; "to be or not to be" - Shakespeare`, "to exist", []string{"to be or not to be - Shakespeare"}},
		{`x; "one"; "two"`, "x", []string{"one", "two"}},
	}
	for _, tt := range tests {
		def, ex := splitGloss(tt.in)
		if def != tt.def || !reflect.DeepEqual(ex, tt.examples) {
			t.Errorf("splitGloss(%q) = %q, %q; want %q, %q", tt.in, def, ex, tt.def, tt.examples)
		}
	}
}
