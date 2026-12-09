package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/sroberts/shelf/internal/dict"
)

var cmdDict = &command{
	name:    "dict",
	summary: "install the offline English dictionary (WordNet) used by define",
	usage:   "dict install [--force] | dict path",
	run: func(ctx context.Context, a *app, args []string) error {
		if len(args) == 0 {
			return fmt.Errorf("%w: expected a subcommand (install, path)", errUsage)
		}
		switch args[0] {
		case "install":
			return dictInstall(ctx, a, args[1:])
		case "path":
			cfg, err := a.config()
			if err != nil {
				return err
			}
			fmt.Println(cfg.Paths.DictDir())
			return nil
		default:
			return fmt.Errorf("%w: unknown subcommand %q", errUsage, args[0])
		}
	},
}

func dictInstall(ctx context.Context, a *app, args []string) error {
	fs := newFlagSet("dict install")
	force := fs.Bool("force", false, "download again even if this release is installed")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, fs.Arg(0))
	}
	cfg, err := a.config()
	if err != nil {
		return err
	}
	dir := cfg.Paths.DictDir()

	if !*force && dict.Installed(dir) {
		fmt.Printf("dictionary already installed in %s\n%s\n", dir, dict.Attribution)
		return nil
	}

	fmt.Fprintf(os.Stderr, "downloading %s\n", dict.Release.URL)
	// A live counter only on a terminal: in a log, a carriage return per
	// chunk is thousands of lines of noise.
	live := term.IsTerminal(int(os.Stderr.Fd()))
	var shown int64 = -1
	progress := func(done, total int64) {
		if !live {
			return
		}
		pct := int64(0)
		if total > 0 {
			pct = done * 100 / total
		}
		if pct == shown {
			return
		}
		shown = pct
		fmt.Fprintf(os.Stderr, "\r  %s of %s (%d%%)", humanSize(done), humanSize(total), pct)
	}
	err = dict.Install(ctx, dir, progress)
	if live {
		fmt.Fprintln(os.Stderr)
	}
	if err != nil {
		return err
	}
	fmt.Printf("installed dictionary in %s\n%s\n", dir, dict.Attribution)
	return nil
}

var cmdDefine = &command{
	name:    "define",
	summary: "look a word up in the offline dictionary",
	usage:   "define WORD... [--json]",
	run: func(ctx context.Context, a *app, args []string) error {
		fs := newFlagSet("define")
		asJSON := fs.Bool("json", false, "emit JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return fmt.Errorf("%w: no word given", errUsage)
		}
		cfg, err := a.config()
		if err != nil {
			return err
		}

		d, err := dict.Open(cfg.Paths.DictDir())
		if errors.Is(err, dict.ErrNotInstalled) {
			return errors.New("no dictionary installed; run 'shelf dict install' first")
		}
		if err != nil {
			return err
		}
		defer d.Close()

		// Several arguments are one phrase, so `shelf define ice cream`
		// finds the collocation rather than two separate words.
		word := strings.Join(fs.Args(), " ")
		res, err := d.Lookup(word)
		if errors.Is(err, dict.ErrNotFound) {
			if *asJSON {
				// An empty entry list, not an error object, keeps the
				// output one shape for jq; the exit status says it failed.
				res.Bases, res.Entries = []string{}, []dict.Entry{}
				if err := emitJSON(defineJSON{Result: res, Source: dict.Attribution}); err != nil {
					return err
				}
			}
			return fmt.Errorf("no entry for %q", word)
		}
		if err != nil {
			return err
		}

		if *asJSON {
			return emitJSON(defineJSON{Result: res, Source: dict.Attribution})
		}
		printDefinition(res)
		return nil
	},
}

// defineJSON is `shelf define --json`: the lookup plus the attribution the
// licence asks to travel with the definitions.
type defineJSON struct {
	dict.Result
	Source string `json:"source"`
}

func printDefinition(res dict.Result) {
	for i, e := range res.Entries {
		if i > 0 {
			fmt.Println()
		}
		fmt.Printf("%s (%s)\n", e.Lemma, e.POS)
		for n, s := range e.Senses {
			fmt.Printf("  %d. %s\n", n+1, s.Definition)
			for _, ex := range s.Examples {
				fmt.Printf("     \"%s\"\n", ex)
			}
			if len(s.Synonyms) > 0 {
				fmt.Printf("     also: %s\n", strings.Join(s.Synonyms, ", "))
			}
		}
		if more := e.Total - len(e.Senses); more > 0 {
			fmt.Printf("  (%d more)\n", more)
		}
	}
	fmt.Printf("\n%s\n", dict.Attribution)
}
