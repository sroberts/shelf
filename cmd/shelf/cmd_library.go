package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/sroberts/shelf/internal/epub"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

// --- scan ---

var cmdScan = &command{
	name:    "scan",
	summary: "index the library directory",
	usage:   "scan [--deep] [--no-covers] [--quiet] [PATH]",
	run: func(ctx context.Context, a *app, args []string) error {
		fs := newFlagSet("scan")
		deep := fs.Bool("deep", false, "rehash and re-read metadata for every file")
		noCovers := fs.Bool("no-covers", false, "skip extracting cover thumbnails (a faster first scan)")
		// Covers are extracted by default now. The flag is still accepted so
		// scripts written for the old opt-in keep running, and --covers=false
		// still means what it says.
		covers := fs.Bool("covers", true, "extract cover thumbnails (the default)")
		quiet := fs.Bool("quiet", false, "print only the summary")
		if err := parseFlags(fs, args); err != nil {
			return err
		}

		cfg, err := a.config()
		if err != nil {
			return err
		}
		root := cfg.LibraryRoot
		if fs.NArg() > 0 {
			root = fs.Arg(0)
		}

		db, err := a.index()
		if err != nil {
			return err
		}

		opts := library.ScanOptions{Deep: *deep, NoCovers: *noCovers || !*covers}
		if !*quiet {
			opts.Progress = func(p library.ScanProgress) {
				switch p.Action {
				case library.ActionAdded, library.ActionUpdated, library.ActionRemoved:
					fmt.Printf("%-9s %s\n", p.Action, p.Path)
				case library.ActionFailed:
					fmt.Fprintf(os.Stderr, "%-9s %s: %v\n", p.Action, p.Path, p.Err)
				}
			}
		}

		res, err := db.Scan(ctx, root, opts)
		if err != nil {
			return err
		}

		fmt.Printf("\n%s: %d added, %d updated, %d unchanged, %d removed, %d skipped\n",
			root, res.Added, res.Updated, res.Unchanged, res.Removed, res.Skipped)
		if res.Covers > 0 {
			fmt.Printf("%d cover(s) added to books indexed without them\n", res.Covers)
		}

		if n := len(res.Errors); n > 0 {
			fmt.Fprintf(os.Stderr, "%d file(s) could not be indexed\n", n)
		}
		return nil
	},
}

// --- ls ---

var cmdLs = &command{
	name:    "ls",
	summary: "list and search books",
	usage:   "ls [--json] [--sort KEY] [--limit N] [--genre G] [QUERY]",
	run: func(ctx context.Context, a *app, args []string) error {
		fs := newFlagSet("ls")
		asJSON := fs.Bool("json", false, "emit newline-delimited JSON")
		sortBy := fs.String("sort", "", "sort key: title, author, series, size, added, modified, path, format (suffix -desc to reverse)")
		limit := fs.Int("limit", 0, "maximum number of results")
		paths := fs.Bool("paths", false, "print only file paths")
		genre := fs.String("genre", "", "only books shelf serve's AI model classified into this genre (see 'shelf genres')")
		if err := parseFlags(fs, args); err != nil {
			return err
		}

		db, err := a.index()
		if err != nil {
			return err
		}

		// Genres live in ai.db, not the index, so a genre filter is applied
		// after the search and the limit after the filter.
		genres := a.genres()
		opts := library.SearchOptions{OrderBy: *sortBy}
		if *genre == "" {
			opts.Limit = *limit
		}
		query := strings.Join(fs.Args(), " ")
		books, err := db.Search(query, opts)
		if err != nil {
			return err
		}
		if *genre != "" {
			books = slices.DeleteFunc(books, func(b *library.Book) bool {
				return !strings.EqualFold(genres[b.SHA256], *genre)
			})
			if *limit > 0 && len(books) > *limit {
				books = books[:*limit]
			}
		}

		// Reading progress is looked up once for the whole listing rather than
		// per book: it is one query against a separate store, and the join is
		// by document id in memory.
		byDoc := a.progress()

		switch {
		case *asJSON:
			for _, b := range books {
				out := toJSONWithProgress(b, byDoc)
				out.Genre = genres[b.SHA256]
				if err := emitJSON(out); err != nil {
					return err
				}
			}
		case *paths:
			for _, b := range books {
				fmt.Println(b.Path)
			}
		default:
			printBookTable(books, byDoc, genres)
		}
		return nil
	},
}

func printBookTable(books []*library.Book, byDoc map[string]kosync.Progress, genres map[string]string) {
	if len(books) == 0 {
		fmt.Fprintln(os.Stderr, "no books match")
		return
	}

	// The read column only appears when there is progress to show, so a
	// library with no sync configured looks exactly as it did before.
	showRead := false
	for _, b := range books {
		if percentFor(b, byDoc) != nil {
			showRead = true
			break
		}
	}

	// Likewise the genre column, which only shelf serve with AI fills in.
	showGenre := false
	for _, b := range books {
		if genres[b.SHA256] != "" {
			showGenre = true
			break
		}
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	header := "TITLE\tAUTHOR\tSERIES\tFORMAT\tSIZE"
	if showGenre {
		header += "\tGENRE"
	}
	if showRead {
		header += "\tREAD"
	}
	fmt.Fprintln(w, header)

	for _, b := range books {
		series := b.Series
		if series != "" && b.SeriesIndex != 0 {
			series = fmt.Sprintf("%s #%s", series,
				strconv.FormatFloat(b.SeriesIndex, 'f', -1, 64))
		}
		row := fmt.Sprintf("%s\t%s\t%s\t%s\t%s",
			truncate(b.DisplayTitle(), 50),
			truncate(b.DisplayAuthor(), 28),
			truncate(series, 24),
			b.Format,
			humanSize(b.Size))

		if showGenre {
			row += "\t" + genres[b.SHA256]
		}
		if showRead {
			read := ""
			if pct := percentFor(b, byDoc); pct != nil {
				read = kosync.FormatPercent(*pct)
			}
			row += "\t" + read
		}
		fmt.Fprintln(w, row)
	}
	w.Flush()
}

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	if n <= 1 {
		return string(runes[:n])
	}
	return string(runes[:n-1]) + "…"
}

// --- meta ---

var cmdMeta = &command{
	name:    "meta",
	summary: "show or edit a book's metadata",
	usage:   "meta BOOK [--set FIELD=VALUE]... [--json]",
	run: func(ctx context.Context, a *app, args []string) error {
		fs := newFlagSet("meta")
		var sets multiFlag
		fs.Var(&sets, "set", "set a field: title, author, series, series_index, language, publisher, date, tags (repeatable)")
		asJSON := fs.Bool("json", false, "emit JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("%w: expected exactly one book", errUsage)
		}

		db, err := a.index()
		if err != nil {
			return err
		}

		book, err := resolveBook(db, fs.Arg(0))
		if err != nil {
			return err
		}

		if len(sets) == 0 {
			genre := a.genres()[book.SHA256]
			if *asJSON {
				out := toJSONWithProgress(book, a.progress())
				out.Genre = genre
				return emitJSON(out)
			}
			printMetadata(book, genre)
			return nil
		}

		if book.Format != library.FormatEPUB {
			return fmt.Errorf("metadata editing is only supported for EPUB, not %s", book.Format)
		}

		patch, err := buildPatch(sets)
		if err != nil {
			return err
		}

		// Write to the file first. The index is derived, so it is refreshed
		// from the file rather than being updated in parallel with it.
		if err := epub.Write(book.Path, patch); err != nil {
			return err
		}
		if err := rescanOne(db, book.Path); err != nil {
			return err
		}

		updated, err := db.ByPath(book.Path)
		if err != nil {
			return err
		}
		if *asJSON {
			return emitJSON(toJSON(updated))
		}
		printMetadata(updated, a.genres()[updated.SHA256])
		return nil
	},
}

// buildPatch converts --set arguments into an epub.Patch.
func buildPatch(sets multiFlag) (epub.Patch, error) {
	var p epub.Patch

	for _, s := range sets {
		key, value, ok := strings.Cut(s, "=")
		if !ok {
			return p, fmt.Errorf("%w: --set expects FIELD=VALUE, got %q", errUsage, s)
		}
		key = strings.ToLower(strings.TrimSpace(key))

		switch key {
		case "title":
			p.Title = &value
		case "title_sort", "titlesort":
			p.TitleSort = &value
		case "language", "lang":
			p.Language = &value
		case "publisher":
			p.Publisher = &value
		case "date", "pubdate":
			p.Date = &value
		case "description":
			p.Description = &value
		case "series":
			p.Series = &value

		case "series_index", "index":
			if strings.TrimSpace(value) == "" {
				return p, fmt.Errorf("series_index requires a number")
			}
			f, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return p, fmt.Errorf("series_index %q is not a number", value)
			}
			p.SeriesIndex = &f

		case "author", "authors":
			var authors []epub.Creator
			for _, name := range splitList(value) {
				authors = append(authors, epub.Creator{Name: name})
			}
			p.Authors = &authors

		case "tags", "subjects":
			tags := splitList(value)
			p.Subjects = &tags

		default:
			return p, fmt.Errorf("%w: unknown field %q", errUsage, key)
		}
	}
	return p, nil
}

// splitList parses a comma-separated value, dropping empty entries so that
// `--set tags=` clears the list.
func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func printMetadata(b *library.Book, genre string) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "%s\t%s\n", k, v)
		}
	}

	row("path", b.Path)
	// Printed in the form BOOK arguments accept, so it can be pasted straight
	// into `shelf rm` or `shelf meta`.
	row("id", fmt.Sprintf("id:%d", b.ID))
	row("title", b.DisplayTitle())
	row("author", b.DisplayAuthor())
	row("author sort", b.AuthorSort)
	if b.Series != "" {
		row("series", fmt.Sprintf("%s #%s", b.Series,
			strconv.FormatFloat(b.SeriesIndex, 'f', -1, 64)))
	}
	row("format", string(b.Format))
	row("size", humanSize(b.Size))
	row("language", b.Language)
	row("publisher", b.Publisher)
	row("published", b.PubDate)
	row("tags", strings.Join(b.Tags, ", "))
	row("genre", genre)
	for scheme, value := range b.Identifiers {
		row(scheme, value)
	}
	row("sha256", b.SHA256)
	w.Flush()
}

// resolveBook finds a book by path or by a unique title match, so the CLI
// accepts both `shelf meta ~/Books/x.epub` and `shelf meta earthsea`. An index
// id is honoured only when spelled `id:42`: ids are never shown and change
// whenever index.db is rebuilt, so a bare number that matched no title (a
// year, a typo) must not silently select an unrelated book for `rm -y`.
func resolveBook(db *library.DB, ref string) (*library.Book, error) {
	if rest, ok := strings.CutPrefix(ref, "id:"); ok {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid book id %q", ref)
		}
		b, err := db.ByID(id)
		if err != nil {
			return nil, fmt.Errorf("no book with id %d", id)
		}
		return b, nil
	}
	if abs, err := filepath.Abs(ref); err == nil {
		if b, err := db.ByPath(abs); err == nil {
			return b, nil
		}
	}
	if b, err := db.ByPath(ref); err == nil {
		return b, nil
	}

	books, err := db.Search(ref, library.SearchOptions{Limit: 10})
	if err != nil {
		return nil, err
	}
	switch len(books) {
	case 0:
		return nil, fmt.Errorf("no book matches %q", ref)
	case 1:
		return books[0], nil
	default:
		var b strings.Builder
		fmt.Fprintf(&b, "%q matches %d books:\n", ref, len(books))
		for _, book := range books {
			fmt.Fprintf(&b, "  %s\n", book.Path)
		}
		return nil, fmt.Errorf("%s", b.String())
	}
}

// rescanOne refreshes the index entry for a single file after it changed on disk.
func rescanOne(db *library.DB, path string) error {
	_, err := db.Scan(context.Background(), filepath.Dir(path), library.ScanOptions{NoBackfill: true})
	return err
}

// --- import ---

var cmdImport = &command{
	name:    "import",
	summary: "add files to the library",
	usage:   "import [--move|--copy|--link] [--template T] [--dry-run] PATH...",
	run: func(ctx context.Context, a *app, args []string) error {
		fs := newFlagSet("import")
		move := fs.Bool("move", false, "move the source files")
		link := fs.Bool("link", false, "hard link instead of copying")
		tmpl := fs.String("template", "", "naming template (default: from config)")
		dryRun := fs.Bool("dry-run", false, "show destinations without changing anything")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return fmt.Errorf("%w: no files given", errUsage)
		}
		if *move && *link {
			return fmt.Errorf("%w: --move and --link are mutually exclusive", errUsage)
		}

		cfg, err := a.config()
		if err != nil {
			return err
		}
		db, err := a.index()
		if err != nil {
			return err
		}

		mode := library.ImportCopy
		switch {
		case *move:
			mode = library.ImportMove
		case *link:
			mode = library.ImportLink
		}

		template := cfg.NamingTemplate
		if *tmpl != "" {
			template = *tmpl
		}

		results, err := db.Import(ctx, cfg.LibraryRoot, fs.Args(), library.ImportOptions{
			Mode:     mode,
			Template: template,
			DryRun:   *dryRun,
		})
		if err != nil {
			return err
		}

		var failed int
		for _, r := range results {
			if r.Err != nil {
				failed++
				fmt.Fprintf(os.Stderr, "skipped %s: %v\n", r.Source, r.Err)
				continue
			}
			fmt.Printf("%s -> %s\n", r.Source, r.Dest)
		}

		if *dryRun {
			return nil
		}
		// Index what was just imported so `shelf ls` reflects it immediately.
		if _, err := db.Scan(ctx, cfg.LibraryRoot, library.ScanOptions{}); err != nil {
			return err
		}
		if failed > 0 {
			return fmt.Errorf("%d of %d file(s) could not be imported", failed, len(results))
		}
		return nil
	},
}

// --- tags ---

var cmdTags = &command{
	name:    "tags",
	summary: "list tags with book counts",
	usage:   "tags [--json]",
	run: func(ctx context.Context, a *app, args []string) error {
		fs := newFlagSet("tags")
		asJSON := fs.Bool("json", false, "emit newline-delimited JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}

		db, err := a.index()
		if err != nil {
			return err
		}
		tags, err := db.Tags()
		if err != nil {
			return err
		}

		if *asJSON {
			for _, t := range tags {
				if err := emitJSON(t); err != nil {
					return err
				}
			}
			return nil
		}

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		for _, t := range tags {
			fmt.Fprintf(w, "%s\t%d\n", t.Tag, t.Count)
		}
		return w.Flush()
	},
}

// multiFlag collects a repeatable string flag.
type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// --- rm / delete ---

var cmdRm = &command{
	name:    "rm",
	summary: "delete books from the database and remove their files",
	usage:   "rm [--yes] [--dry-run] [--quiet] BOOK...",
	run:     runRm,
}

var cmdDelete = &command{
	name:    "delete",
	summary: "delete books from the database and remove their files",
	usage:   "delete [--yes] [--dry-run] [--quiet] BOOK...",
	run:     runRm,
}

func runRm(ctx context.Context, a *app, args []string) error {
	fs := newFlagSet("rm")
	yes := fs.Bool("yes", false, "do not prompt for confirmation")
	fs.BoolVar(yes, "y", false, "alias for --yes")
	dryRun := fs.Bool("dry-run", false, "show what would be deleted without changing anything")
	quiet := fs.Bool("quiet", false, "suppress progress messages")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("%w: expected at least one book", errUsage)
	}

	cfg, err := a.config()
	if err != nil {
		return err
	}
	db, err := a.index()
	if err != nil {
		return err
	}

	var targets []*library.Book
	seen := map[string]bool{}
	for _, arg := range fs.Args() {
		b, err := resolveBook(db, arg)
		if err != nil {
			return err
		}
		if !seen[b.Path] {
			seen[b.Path] = true
			targets = append(targets, b)
		}
	}

	if *dryRun {
		for _, b := range targets {
			fmt.Printf("would delete %s (%s)\n", b.Path, b.DisplayTitle())
		}
		return nil
	}

	if !*yes {
		if !confirmDeleteBooks(targets) {
			return errors.New("cancelled")
		}
	}

	for _, b := range targets {
		if err := db.DeleteBook(b.Path); err != nil {
			// Books already deleted in this run have left their shelves via the
			// index's cascade; persist that before failing, or shelves.toml keeps
			// naming files that no longer exist.
			return errors.Join(err, a.saveShelves())
		}
		library.PruneEmptyDirs(cfg.LibraryRoot, b.Path)
		if !*quiet {
			fmt.Printf("deleted %s\n", b.Path)
		}
	}

	return a.saveShelves()
}

func confirmDeleteBooks(targets []*library.Book) bool {
	fmt.Fprintf(os.Stderr, "The following book(s) will be deleted and their file(s) removed from disk:\n")
	for _, b := range targets {
		fmt.Fprintf(os.Stderr, "  • %s (%s)\n", b.DisplayTitle(), b.Path)
	}
	return confirm(fmt.Sprintf("Delete %d book(s)?", len(targets)))
}
