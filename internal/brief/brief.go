// Package brief builds the morning brief: one book that gathers the mail
// shelf imported over the last day, put in the library and queued for the
// reader, which has it waiting when it is picked up.
//
// Each item is a section: the issue's title, who sent it, and its summary (the
// one the mail poller had the LLM write at import) or, without one, the start
// of its text. With an LLM configured the brief also opens with a short
// overview of the whole day. The issues themselves stay in the library under
// Mail/; the brief only points at them.
package brief

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sroberts/shelf/internal/epub"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

// Template is where briefs land in the library.
const Template = "Briefs/{title}"

// Series groups the briefs, so a query shelf such as series:Briefs finds them.
const Series = "Briefs"

const (
	// maxItems bounds one brief. A day with more mail than this is a backlog,
	// and a brief that long is no longer brief.
	maxItems = 40
	// excerptChars is how much of an issue's text stands in for a summary.
	excerptChars = 600
	// overviewInputChars bounds what the overview prompt carries.
	overviewInputChars = 12000
)

// Deliveries queues the brief; *kosync.Store satisfies it.
type Deliveries interface {
	EnqueueNewDelivery(username, sha256, title, source string) (bool, error)
}

// Chat asks the operator's LLM one question; ai.Client.Chat, without the model.
type Chat func(ctx context.Context, system, user string, maxTokens int) (string, error)

// Builder makes briefs.
type Builder struct {
	DB          *library.DB
	LibraryRoot string
	// StageDir holds the book while it is built, before import moves it in.
	StageDir string

	Title    string        // default "Morning Brief"
	Lookback time.Duration // default 24h
	Location *time.Location

	// Chat, when set, writes the overview. A failure only leaves it out.
	Chat Chat
	// Deliveries and Account, when both set, queue the brief for the reader.
	Deliveries Deliveries
	Account    string

	Log *slog.Logger
	Now func() time.Time
}

// Result is what one Build did.
type Result struct {
	// Day is the local date the brief is for, as YYYY-MM-DD.
	Day string
	// Items is how many issues it gathered. Zero means no brief was built.
	Items int
	// Book is the brief in the library, nil when there was nothing to put
	// in one.
	Book *library.Book
	// Existed is true when today's brief was already in the library.
	Existed bool
	// Queued is true when this run queued it for the reader.
	Queued bool
}

// Build makes today's brief, unless it exists, and queues it. Running it
// twice in a day builds once: the brief is keyed by its date. A day with no
// mail builds nothing, so the reader is not sent an empty book.
func (b *Builder) Build(ctx context.Context) (*Result, error) {
	now := b.now()
	day := now.In(b.loc()).Format("2006-01-02")
	res := &Result{Day: day}

	existing, err := b.find(day)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		// Queue again in case a crash came between import and queuing; an
		// already queued brief is left as it is.
		res.Existed, res.Book = true, existing
		res.Queued, err = b.queue(existing)
		return res, err
	}

	items, err := b.gather(now)
	if err != nil {
		return nil, err
	}
	res.Items = len(items)
	if len(items) == 0 {
		return res, nil
	}

	book := b.compose(ctx, day, now, items)
	built, err := b.importBook(ctx, day, book)
	if err != nil {
		return nil, err
	}
	res.Book = built
	res.Queued, err = b.queue(built)
	return res, err
}

// item is one issue in a brief.
type item struct {
	book    *library.Book
	summary string // the import-time summary, if any
	excerpt []string
}

// gather collects the mail imported within the lookback, oldest first.
func (b *Builder) gather(now time.Time) ([]item, error) {
	books, err := b.DB.All()
	if err != nil {
		return nil, err
	}
	since := now.Add(-b.lookback()).Unix()

	var mail []*library.Book
	for _, bk := range books {
		if strings.HasPrefix(bk.Identifiers["shelf"], "mail:") && bk.AddedUnix >= since {
			mail = append(mail, bk)
		}
	}
	sort.SliceStable(mail, func(i, j int) bool {
		if mail[i].AddedUnix != mail[j].AddedUnix {
			return mail[i].AddedUnix < mail[j].AddedUnix
		}
		return mail[i].Path < mail[j].Path
	})
	if len(mail) > maxItems {
		b.log().Info("brief has more mail than it holds; keeping the newest", "mail", len(mail), "kept", maxItems)
		mail = mail[len(mail)-maxItems:]
	}

	out := make([]item, 0, len(mail))
	for _, bk := range mail {
		it := item{book: bk, summary: bk.Description()}
		if it.summary == "" {
			it.excerpt = excerpt(bk)
		}
		out = append(out, it)
	}
	return out, nil
}

// excerpt is the start of a mail book's text, a few paragraphs long. A book
// that cannot be read gets none; its heading still appears.
func excerpt(bk *library.Book) []string {
	f, err := epub.Open(bk.Path)
	if err != nil {
		return nil
	}
	defer f.Close()
	blocks, err := f.Blocks(0)
	if err != nil {
		return nil
	}
	var out []string
	n := 0
	for _, bl := range blocks {
		text := strings.TrimSpace(bl.Text)
		// The book opens with its own title as a heading.
		if text == "" || text == bk.Title {
			continue
		}
		if n+len(text) > excerptChars {
			if n == 0 {
				out = append(out, truncate(text, excerptChars))
			}
			break
		}
		out = append(out, text)
		n += len(text)
	}
	return out
}

// truncate cuts s to at most n bytes at a word boundary, marking the cut.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := strings.ToValidUTF8(s[:n], "")
	if i := strings.LastIndexByte(cut, ' '); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

// compose lays the brief out.
func (b *Builder) compose(ctx context.Context, day string, now time.Time, items []item) epub.SimpleBook {
	date, _ := time.ParseInLocation("2006-01-02", day, time.UTC)
	book := epub.SimpleBook{
		Identifier: "urn:shelf:brief:" + day,
		Title:      b.title() + " " + day,
		Authors:    []string{"shelf"},
		Date:       date,
		Series:     Series,
		Subjects:   []string{"brief"},
	}

	noun := "issues"
	if len(items) == 1 {
		noun = "issue"
	}
	since := now.Add(-b.lookback()).In(b.loc())
	book.Description = fmt.Sprintf("%d %s from your mail since %s.", len(items), noun, since.Format("Mon 15:04"))

	if overview := b.overview(ctx, items); len(overview) > 0 {
		book.Paragraphs = overview
	} else {
		book.Paragraphs = []string{book.Description}
	}

	for _, it := range items {
		sec := epub.Section{
			Heading: strings.TrimSpace(it.book.Title),
			Byline:  byline(it.book),
		}
		if it.summary != "" {
			sec.Paragraphs = []string{it.summary}
		} else {
			sec.Paragraphs = it.excerpt
		}
		book.Sections = append(book.Sections, sec)
	}
	return book
}

// byline says who sent an issue, and where its full text is.
func byline(bk *library.Book) string {
	from := bk.DisplayAuthor()
	if s := strings.TrimSpace(bk.Series); s != "" && s != "Mail" {
		from = s + ", " + from
	}
	if from == "" {
		return "Full issue in your library"
	}
	return from + ". Full issue in your library"
}

// overview asks the LLM for a few sentences on the day as a whole. Nil when
// there is no LLM, or it fails: the brief stands without one.
func (b *Builder) overview(ctx context.Context, items []item) []string {
	if b.Chat == nil {
		return nil
	}
	const system = "You write the opening of a morning news brief built from the email newsletters " +
		"a person received in the last day. You are given each issue's title, sender and summary. " +
		"Write one or two short paragraphs that say what mattered most across them, naming the " +
		"newsletters. Plain prose only: no preamble, no headings, no lists, no markdown."

	var in strings.Builder
	for _, it := range items {
		text := it.summary
		if text == "" {
			text = strings.Join(it.excerpt, " ")
		}
		entry := fmt.Sprintf("Title: %s\nFrom: %s\nSummary: %s\n\n", it.book.Title, it.book.DisplayAuthor(), text)
		if in.Len()+len(entry) > overviewInputChars {
			break
		}
		in.WriteString(entry)
	}

	text, err := b.Chat(ctx, system, in.String(), 600)
	if err != nil {
		b.log().Warn("brief overview failed; building without one", "err", err)
		return nil
	}
	var out []string
	for _, p := range strings.Split(text, "\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// importBook writes the brief and moves it into the library.
func (b *Builder) importBook(ctx context.Context, day string, book epub.SimpleBook) (*library.Book, error) {
	var buf bytes.Buffer
	if err := epub.WriteSimple(&buf, book); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.StageDir, 0o700); err != nil {
		return nil, err
	}
	staged := filepath.Join(b.StageDir, "brief-"+day+".epub")
	if err := os.WriteFile(staged, buf.Bytes(), 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(staged) // a no-op once Import has moved it

	results, err := b.DB.Import(ctx, b.LibraryRoot, []string{staged}, library.ImportOptions{
		Mode: library.ImportMove, Template: Template,
	})
	if err != nil {
		return nil, err
	}
	if len(results) != 1 {
		return nil, errors.New("brief: import produced no result")
	}
	if results[0].Err != nil {
		return nil, results[0].Err
	}
	dest := results[0].Dest
	// Import places the file but does not index it.
	if _, err := b.DB.Scan(ctx, filepath.Dir(dest), library.ScanOptions{NoBackfill: true}); err != nil {
		return nil, fmt.Errorf("index %s: %w", dest, err)
	}
	return b.DB.ByPath(dest)
}

// find returns the brief already built for day, or nil.
func (b *Builder) find(day string) (*library.Book, error) {
	books, err := b.DB.All()
	if err != nil {
		return nil, err
	}
	for _, bk := range books {
		if bk.Identifiers["shelf"] == "brief:"+day {
			return bk, nil
		}
	}
	return nil, nil
}

// queue puts the brief on the reader's queue, once.
func (b *Builder) queue(bk *library.Book) (bool, error) {
	if b.Deliveries == nil || b.Account == "" {
		return false, nil
	}
	ok, err := b.Deliveries.EnqueueNewDelivery(b.Account, bk.SHA256, bk.DisplayTitle(), kosync.DeliverySourceBrief)
	if err != nil {
		return false, fmt.Errorf("queue the brief for %q: %w", b.Account, err)
	}
	return ok, nil
}

func (b *Builder) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Builder) loc() *time.Location {
	if b.Location != nil {
		return b.Location
	}
	return time.Local
}

func (b *Builder) lookback() time.Duration {
	if b.Lookback > 0 {
		return b.Lookback
	}
	return 24 * time.Hour
}

func (b *Builder) title() string {
	if t := strings.TrimSpace(b.Title); t != "" {
		return t
	}
	return "Morning Brief"
}

func (b *Builder) log() *slog.Logger {
	if b.Log != nil {
		return b.Log
	}
	return slog.New(slog.DiscardHandler)
}
