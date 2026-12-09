package dict

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// rule is one of WordNet's detachment rules: a suffix and what replaces it.
type rule struct{ suffix, repl string }

// rules are morphy's detachment rules, from WordNet's morph.c. They
// over-generate on purpose ("boxes" yields "boxe" and "box"); a candidate is
// kept only if the index has it, which is what makes the crude rules safe.
var rules = map[POS][]rule{
	Noun: {
		{"s", ""}, {"ses", "s"}, {"xes", "x"}, {"zes", "z"},
		{"ches", "ch"}, {"shes", "sh"}, {"men", "man"}, {"ies", "y"},
	},
	Verb: {
		{"s", ""}, {"ies", "y"}, {"es", "e"}, {"es", ""},
		{"ed", "e"}, {"ed", ""}, {"ing", "e"}, {"ing", ""},
	},
	Adjective: {
		{"er", ""}, {"est", ""}, {"er", "e"}, {"est", "e"},
	},
	// Adverbs have no rules, only the exception list.
}

// normalize turns tapped or typed text into WNDB's key form: NFC, lowercase,
// punctuation trimmed from both ends, curly apostrophes made straight (books
// set "o’clock", WordNet spells "o'clock"), and the spaces of a collocation
// joined with underscores, so "Ice  cream," becomes "ice_cream".
func normalize(s string) string {
	s = norm.NFC.String(s)
	s = strings.ToLower(s)
	s = strings.NewReplacer("’", "'", "‘", "'").Replace(s)
	s = strings.TrimFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	return strings.Join(strings.Fields(s), "_")
}

type base struct {
	lemma string
	line  []byte // its index line
}

// morphy returns the base forms of w that p's index has an entry for, w itself
// first when it is one. This is WordNet's morphy: the word as given, then the
// exception list (irregulars: "geese" → "goose", "ran" → "run"), then the
// detachment rules.
func (d *Dict) morphy(p part, w string) ([]base, error) {
	var (
		out  []base
		seen = map[string]bool{}
	)
	try := func(cand string) error {
		if cand == "" || seen[cand] {
			return nil
		}
		seen[cand] = true
		lines, err := p.index.lookup(cand)
		if err != nil || len(lines) == 0 {
			return err
		}
		out = append(out, base{lemma: cand, line: lines[0]})
		return nil
	}

	if err := try(w); err != nil {
		return nil, err
	}
	forms, err := inflections(p, w)
	if err != nil {
		return nil, err
	}
	for _, f := range forms {
		if err := try(f); err != nil {
			return nil, err
		}
	}

	// Rules on the whole collocation already inflect its last word, which is
	// where a noun phrase inflects ("ice creams"). A phrasal verb inflects its
	// first ("ran away", "giving up"), so morph that word and rejoin.
	if p.pos == Verb {
		if first, rest, ok := strings.Cut(w, "_"); ok {
			forms, err := inflections(p, first)
			if err != nil {
				return nil, err
			}
			for _, f := range forms {
				if err := try(f + "_" + rest); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// inflections lists candidate base forms of w from the exception list and the
// detachment rules, unchecked against the index.
func inflections(p part, w string) ([]string, error) {
	var out []string
	lines, err := p.exc.lookup(w)
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		// "inflected base [base...]"
		out = append(out, strings.Fields(string(l))[1:]...)
	}

	// morph.c leaves a noun ending in "ss" alone ("glass" is not a plural of
	// "glas"), and anything of two letters or fewer.
	if p.pos == Noun && (strings.HasSuffix(w, "ss") || len(w) <= 2) {
		return out, nil
	}
	for _, r := range rules[p.pos] {
		if stem, ok := strings.CutSuffix(w, r.suffix); ok && stem+r.repl != "" {
			out = append(out, stem+r.repl)
		}
	}
	return out, nil
}
