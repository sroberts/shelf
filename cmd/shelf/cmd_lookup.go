package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/sroberts/shelf/internal/epub"
	"github.com/sroberts/shelf/internal/library"
)

// The CLI side of the web reader's lookups: finding a phrase inside a book,
// and the highlights saved while reading. Positions are the reader's own and
// already have `shelf progress`.

var cmdSearchIn = &command{
	name:    "search-in",
	summary: "find a word or phrase inside a book",
	usage:   "search-in BOOK PHRASE... [--limit N] [--json]",
	run: func(_ context.Context, a *app, args []string) error {
		fs := newFlagSet("search-in")
		limit := fs.Int("limit", 20, "most matches to show (1-500)")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() < 2 {
			return fmt.Errorf("%w: expected a book and a phrase", errUsage)
		}
		if *limit < 1 || *limit > 500 {
			return fmt.Errorf("%w: --limit must be from 1 to 500", errUsage)
		}
		db, err := a.index()
		if err != nil {
			return err
		}
		b, err := resolveBook(db, fs.Arg(0))
		if err != nil {
			return err
		}
		if b.Format != library.FormatEPUB {
			return fmt.Errorf("searching inside a book works for EPUBs; %s is %s", b.DisplayTitle(), strings.ToUpper(string(b.Format)))
		}
		f, err := epub.Open(b.Path)
		if err != nil {
			return fmt.Errorf("open %s: %w", b.DisplayTitle(), err)
		}
		defer f.Close()
		query := strings.Join(fs.Args()[1:], " ")
		hits, err := f.Search(query, *limit)
		if err != nil {
			return err
		}
		if *asJSON {
			type hit struct {
				Percentage float64 `json:"percentage"`
				Pointer    string  `json:"pointer"`
				Snippet    string  `json:"snippet"`
			}
			out := struct {
				Book  bookJSON `json:"book"`
				Query string   `json:"query"`
				Hits  []hit    `json:"hits"`
			}{Book: toJSON(b), Query: query, Hits: []hit{}}
			for _, h := range hits {
				out.Hits = append(out.Hits, hit{h.Percentage, h.XPointer, h.Snippet})
			}
			return emitJSON(out)
		}
		if len(hits) == 0 {
			// An error, so the exit status says so, as define's does.
			return fmt.Errorf("%q does not occur in %s", query, b.DisplayTitle())
		}
		for _, h := range hits {
			fmt.Printf("%3.0f%%  %s\n", h.Percentage*100, h.Snippet)
		}
		return nil
	},
}

var cmdHighlights = &command{
	name:    "highlights",
	summary: "list the highlights and notes saved in a book in the web reader",
	usage:   "highlights BOOK [--user NAME] [--json]",
	run: func(_ context.Context, a *app, args []string) error {
		fs := newFlagSet("highlights")
		user := fs.String("user", "", "whose highlights (default: [kosync] user)")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("%w: expected one book", errUsage)
		}
		who, err := a.progressUser(*user)
		if err != nil {
			return err
		}
		db, err := a.index()
		if err != nil {
			return err
		}
		b, err := resolveBook(db, fs.Arg(0))
		if err != nil {
			return err
		}
		store, err := a.progressStore()
		if err != nil {
			return err
		}
		defer store.Close()
		list, err := store.Highlights(who, b.SHA256)
		if err != nil {
			return err
		}
		if *asJSON {
			return emitJSON(map[string]any{"book": toJSON(b), "user": who, "highlights": list})
		}
		if len(list) == 0 {
			fmt.Printf("%s has no highlights in %s\n", who, b.DisplayTitle())
			return nil
		}
		for _, h := range list {
			fmt.Printf("%3.0f%%  %s\n", h.Percentage*100, h.Text)
			if h.Note != "" {
				fmt.Printf("      note: %s\n", h.Note)
			}
		}
		return nil
	},
}
