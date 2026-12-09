// Package dict looks words up in a local copy of WordNet.
//
// The database is the classic WordNet file format (WNDB): a sorted
// index.<pos> per part of speech, a data.<pos> holding the synsets the index
// points into by byte offset, and a <pos>.exc of irregular inflections. None
// of it is loaded into memory. A lookup binary-searches the index files on
// disk and reads the few synset lines it needs, so an open Dict costs a dozen
// file handles and nothing else.
//
// The files come from Open English WordNet (see Install), downloaded once into
// shelf's data directory. Nothing is looked up over the network: a reader's
// dictionary lookups stay on the machine.
package dict

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// POS is a part of speech, spelled out because it is shown to readers.
type POS string

const (
	Noun      POS = "noun"
	Verb      POS = "verb"
	Adjective POS = "adjective"
	Adverb    POS = "adverb"
)

// posOrder is the order results are grouped in, and the WNDB file suffix for
// each. WordNet's own browsers list nouns first, and so does every dictionary.
var posOrder = []struct {
	pos    POS
	suffix string
}{
	{Noun, "noun"},
	{Verb, "verb"},
	{Adjective, "adj"},
	{Adverb, "adv"},
}

// MaxSenses caps the senses returned per part of speech. "run" has 41 verb
// senses; a reader looking a word up mid-page wants the common ones, which
// WordNet lists first, and a count of what was left out.
const MaxSenses = 8

var (
	// ErrNotInstalled means the WordNet files are not in the directory.
	ErrNotInstalled = errors.New("dictionary not installed")
	// ErrNotFound means no part of speech has an entry for the word or any
	// base form of it.
	ErrNotFound = errors.New("word not found")
)

// Result is everything the dictionary has for one looked-up word.
type Result struct {
	// Query is the text as asked; Word is it normalized for lookup
	// (lowercase, punctuation trimmed, spaces in a collocation kept).
	Query string `json:"query"`
	Word  string `json:"word"`
	// Bases are the distinct dictionary forms found, "goose" for "geese".
	Bases   []string `json:"bases"`
	Entries []Entry  `json:"entries"`
}

// Entry is one base form in one part of speech.
type Entry struct {
	POS    POS     `json:"pos"`
	Lemma  string  `json:"lemma"`
	Senses []Sense `json:"senses"`
	// Total is how many senses WordNet has, which exceeds len(Senses) when
	// the list was capped at MaxSenses.
	Total int `json:"total"`
}

// Sense is one meaning: a synset seen from the lemma that was looked up.
type Sense struct {
	Definition string   `json:"definition"`
	Examples   []string `json:"examples,omitempty"`
	// Synonyms are the synset's other lemmas, with spaces for underscores.
	Synonyms []string `json:"synonyms,omitempty"`
}

type part struct {
	pos   POS
	index *sortedFile
	exc   *sortedFile
	data  *os.File
}

// Dict is an open WordNet database. It is safe for concurrent use: every read
// is a ReadAt, which carries its own offset.
type Dict struct {
	dir   string
	parts []part
}

// requiredFiles is what a complete install holds.
func requiredFiles() []string {
	var names []string
	for _, p := range posOrder {
		names = append(names, "index."+p.suffix, "data."+p.suffix, p.suffix+".exc")
	}
	return names
}

// Open opens the WordNet files in dir. It returns ErrNotInstalled, wrapped,
// when any of them is missing, which is the state before `shelf dict install`.
func Open(dir string) (*Dict, error) {
	d := &Dict{dir: dir}
	for _, name := range requiredFiles() {
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s missing from %s", ErrNotInstalled, name, dir)
		}
	}
	for _, p := range posOrder {
		idx, err := openSorted(filepath.Join(dir, "index."+p.suffix))
		if err != nil {
			d.Close()
			return nil, err
		}
		exc, err := openSorted(filepath.Join(dir, p.suffix+".exc"))
		if err != nil {
			idx.Close()
			d.Close()
			return nil, err
		}
		data, err := os.Open(filepath.Join(dir, "data."+p.suffix))
		if err != nil {
			idx.Close()
			exc.Close()
			d.Close()
			return nil, err
		}
		d.parts = append(d.parts, part{pos: p.pos, index: idx, exc: exc, data: data})
	}
	return d, nil
}

// Dir is the directory the dictionary was opened from.
func (d *Dict) Dir() string { return d.dir }

// Close releases the file handles.
func (d *Dict) Close() error {
	var first error
	for _, p := range d.parts {
		for _, c := range []interface{ Close() error }{p.index, p.exc, p.data} {
			if err := c.Close(); err != nil && first == nil {
				first = err
			}
		}
	}
	d.parts = nil
	return first
}

// Lookup finds every part of speech the word, or a base form of it, has an
// entry in. A word with none returns ErrNotFound.
func (d *Dict) Lookup(word string) (Result, error) {
	norm := normalize(word)
	res := Result{Query: word, Word: strings.ReplaceAll(norm, "_", " ")}
	if norm == "" {
		return res, ErrNotFound
	}

	if err := d.collect(&res, norm); err != nil {
		return res, err
	}
	// A possessive is not a form morphy knows: "dog's" is the dog, and a
	// reader tapping a word in running text gets them often.
	if len(res.Entries) == 0 {
		for _, suf := range []string{"'s", "'"} {
			if s, ok := strings.CutSuffix(norm, suf); ok && s != "" {
				if err := d.collect(&res, s); err != nil {
					return res, err
				}
				break
			}
		}
	}
	if len(res.Entries) == 0 {
		return res, ErrNotFound
	}

	seen := map[string]bool{}
	for _, e := range res.Entries {
		if !seen[e.Lemma] {
			seen[e.Lemma] = true
			res.Bases = append(res.Bases, e.Lemma)
		}
	}
	return res, nil
}

func (d *Dict) collect(res *Result, norm string) error {
	for _, p := range d.parts {
		bases, err := d.morphy(p, norm)
		if err != nil {
			return err
		}
		for _, b := range bases {
			e, err := d.entry(p, b.lemma, b.line)
			if err != nil {
				return err
			}
			res.Entries = append(res.Entries, e)
		}
	}
	return nil
}

// entry reads the senses an index line points to.
//
// An index line is: lemma pos synset_cnt p_cnt [ptr_symbol × p_cnt]
// sense_cnt tagsense_cnt [synset_offset × synset_cnt], senses in WordNet's
// order, most frequent first.
func (d *Dict) entry(p part, lemma string, line []byte) (Entry, error) {
	f := strings.Fields(string(line))
	bad := fmt.Errorf("dict: malformed index line for %q in %s", lemma, p.pos)
	if len(f) < 4 {
		return Entry{}, bad
	}
	n, err1 := strconv.Atoi(f[2])
	ptrs, err2 := strconv.Atoi(f[3])
	if err1 != nil || err2 != nil || n < 0 || ptrs < 0 {
		return Entry{}, bad
	}
	first := 4 + ptrs + 2
	if len(f) < first+n {
		return Entry{}, bad
	}
	offsets := f[first : first+n]

	e := Entry{POS: p.pos, Lemma: display(lemma), Total: n}
	for _, o := range offsets[:min(n, MaxSenses)] {
		s, err := d.sense(p, o, lemma)
		if err != nil {
			return Entry{}, err
		}
		e.Senses = append(e.Senses, s)
	}
	return e, nil
}

// sense reads the synset at a data file offset.
//
// A data line is: offset lex_filenum ss_type w_cnt(hex) [word lex_id × w_cnt]
// p_cnt [pointer × p_cnt] [frames] | gloss.
func (d *Dict) sense(p part, offset, lemma string) (Sense, error) {
	off, err := strconv.ParseInt(offset, 10, 64)
	if err != nil {
		return Sense{}, fmt.Errorf("dict: bad synset offset %q", offset)
	}
	line, err := readLineAt(p.data, off)
	if err != nil {
		return Sense{}, err
	}
	// The line opens with its own offset. Checking it catches an index paired
	// with the data file of another release, which would otherwise read
	// someone else's definition from the middle of a line.
	if !bytes.HasPrefix(line, []byte(offset+" ")) {
		return Sense{}, fmt.Errorf("dict: data.%s has no synset at %s; reinstall the dictionary", p.pos, offset)
	}

	head, gloss, _ := strings.Cut(string(line), " | ")
	f := strings.Fields(head)
	var words []string
	if len(f) >= 4 {
		if wc, err := strconv.ParseInt(f[3], 16, 32); err == nil {
			for i := 0; i < int(wc) && 4+2*i < len(f); i++ {
				words = append(words, f[4+2*i])
			}
		}
	}

	s := Sense{}
	s.Definition, s.Examples = splitGloss(strings.TrimSpace(gloss))
	seen := map[string]bool{strings.ToLower(lemma): true}
	for _, w := range words {
		w = stripMarker(w)
		lw := strings.ToLower(w)
		if seen[lw] {
			continue
		}
		seen[lw] = true
		s.Synonyms = append(s.Synonyms, display(w))
	}
	return s, nil
}

// stripMarker drops the syntactic marker WordNet appends to some adjectives:
// (p) predicate, (a) attributive, (ip) immediately postnominal, as in
// "galore(ip)". It is grammar for parsers, not part of the word.
func stripMarker(w string) string {
	for _, m := range []string{"(p)", "(a)", "(ip)"} {
		if s, ok := strings.CutSuffix(w, m); ok {
			return s
		}
	}
	return w
}

func display(lemma string) string { return strings.ReplaceAll(lemma, "_", " ") }

// splitGloss separates a gloss into its definition and examples. WNDB puts
// both in one string, `definition; "example one"; "example two"`, so a part
// that opens with a quote is an example. Semicolons inside quotes do not
// split, and a quote inside a definition (the letter "a") leaves it a
// definition, since only a part that starts with one is an example.
func splitGloss(gloss string) (string, []string) {
	var (
		parts   []string
		inQuote bool
		start   int
	)
	for i := 0; i < len(gloss); i++ {
		switch gloss[i] {
		case '"':
			inQuote = !inQuote
		case ';':
			if !inQuote {
				parts = append(parts, gloss[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, gloss[start:])

	var defs, examples []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, `"`) {
			// Keep any attribution after the closing quote:
			// "to be or not to be" - Shakespeare.
			inner := p[1:]
			if j := strings.LastIndexByte(inner, '"'); j >= 0 {
				inner = strings.TrimSpace(inner[:j] + inner[j+1:])
			}
			if inner != "" {
				examples = append(examples, inner)
			}
			continue
		}
		defs = append(defs, p)
	}
	return strings.Join(defs, "; "), examples
}
