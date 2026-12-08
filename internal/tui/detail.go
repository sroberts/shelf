package tui

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

// detailModel is the right-hand panel: everything known about the book under
// the cursor.
//
// It exists because the table can only afford five columns, and the fields it
// has to drop — tags, publisher, language, the actual path on disk — are the
// ones you go looking for when a book is not where you expect it to be.
//
// Held in a viewport so a book with thirty tags scrolls rather than pushing the
// path off the bottom.
type detailModel struct {
	styles Styles

	vp  viewport.Model
	bar progress.Model

	graphics GraphicsMode

	book      *library.Book
	syncGlyph string
	readPct   float64
	hasRead   bool
	reading   readingInfo
	genre     string

	// now is the clock relative times are measured against, a field so a
	// test can pin it.
	now func() time.Time

	width, height int
	visible       bool

	// covers caches rendered cover art by content hash and cell size.
	//
	// Rendering means decoding a PNG and rescaling it, which is cheap enough
	// once and wasteful sixty times a second while a key is held down. The key
	// includes the size because a resize invalidates the pixels, not just the
	// layout.
	covers map[string]string

	// art holds cover bytes by content hash, fetched one book at a time as the
	// cursor reaches it, because a listing no longer carries covers. A nil
	// entry records a book whose fetch found nothing, so it is not asked for
	// again. A map is a reference, so the copies Bubble Tea makes of this
	// model all see the same entries; only Update writes to it.
	art map[string][]byte
	// pending marks covers requested and not yet arrived, so holding a key
	// down issues one fetch per book rather than one per frame.
	pending map[string]bool
}

// coverLoadedMsg delivers a fetched cover. A nil img means the book had none
// or the read failed; either way the panel shows no art for it.
type coverLoadedMsg struct {
	sum string
	img []byte
}

// wantCover reports the book whose cover the panel needs and does not hold.
func (m detailModel) wantCover() (*library.Book, bool) {
	b := m.book
	if b == nil || !b.HasCover() || m.graphics == GraphicsNone || !m.visible {
		return nil, false
	}
	if _, have := m.art[b.SHA256]; have || m.pending[b.SHA256] {
		return nil, false
	}
	return b, true
}

// coverArrived stores a fetched cover and redraws if it is for this book.
func (m *detailModel) coverArrived(msg coverLoadedMsg) {
	delete(m.pending, msg.sum)
	m.art[msg.sum] = msg.img
	if m.book != nil && m.book.SHA256 == msg.sum {
		m.refresh()
	}
}

// newDetailModel builds the panel with cover art off.
//
// Graphics are opted into by the root model after terminal detection rather
// than detected here. That keeps the zero value safe for the golden tests,
// which compare ANSI-stripped frames and would otherwise pick up whatever
// escape sequences the CI terminal happened to support.
func newDetailModel(styles Styles, graphics GraphicsMode) detailModel {
	bar := progress.New(
		progress.WithDefaultBlend(),
		progress.WithoutPercentage(),
	)

	return detailModel{
		styles:   styles,
		vp:       viewport.New(),
		bar:      bar,
		graphics: graphics,
		visible:  true,
		covers:   map[string]string{},
		art:      map[string][]byte{},
		pending:  map[string]bool{},
		now:      time.Now,
	}
}

// setStyles applies a new theme and redraws, since the content is rendered
// into the viewport ahead of time rather than on every View.
func (m *detailModel) setStyles(styles Styles) {
	m.styles = styles
	m.refresh()
}

// minWidthForDetail is the narrowest terminal that gets a side panel.
//
// Below this the table loses more than the panel adds: a title column under
// about thirty cells stops being readable, and a squeezed panel cannot hold a
// wrapped path either. Both would be bad rather than one being good.
const minWidthForDetail = 90

// detailWidth is how wide the panel should be for a given terminal width.
func detailWidth(total int) int {
	if total < minWidthForDetail {
		return 0
	}
	w := total * 32 / 100
	return clamp(w, 30, 46)
}

func (m *detailModel) setSize(w, h int) {
	m.width, m.height = w, h
	// The viewport renders inside the panel border and padding.
	m.vp.SetWidth(max(1, w-4))
	m.vp.SetHeight(max(1, h-2))
	m.bar.SetWidth(max(6, m.vp.Width()-6))
	m.refresh()
}

// setBook points the panel at a different book.
func (m *detailModel) setBook(b *library.Book, glyph string, pct float64, hasRead bool) {
	same := m.book != nil && b != nil && m.book.Path == b.Path
	m.book, m.syncGlyph, m.readPct, m.hasRead = b, glyph, pct, hasRead
	if !same {
		m.vp.GotoTop()
	}
	m.refresh()
}

// setExtra adds what the book row does not carry: where its reading position
// came from, and its AI genre.
func (m *detailModel) setExtra(r readingInfo, genre string) {
	if m.reading == r && m.genre == genre {
		return
	}
	m.reading, m.genre = r, genre
	m.refresh()
}

func (m *detailModel) refresh() {
	if m.width <= 0 {
		return
	}
	m.vp.SetContent(m.content())
}

func (m detailModel) Update(msg tea.Msg) (detailModel, tea.Cmd) {
	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

// View renders the panel, or nothing when it is hidden or there is no room.
func (m detailModel) View() string {
	if !m.visible || m.width <= 0 {
		return ""
	}
	if m.book == nil {
		return m.styles.Panel.Width(m.width).Height(m.height).
			Render(m.styles.Subtle.Render("no book selected"))
	}

	body := m.vp.View()
	if m.vp.TotalLineCount() > m.vp.Height() {
		// Say the panel has more in it. Without this the cut is invisible and
		// reads as missing metadata rather than as scrollable content.
		body += "\n" + m.styles.Subtle.Render(
			fmt.Sprintf("  ⇧↑/⇧↓  %d%%", int(m.vp.ScrollPercent()*100)))
	}

	// Lip Gloss v2 counts the border inside Width and Height, so the panel is
	// sized to its full allotment rather than to the space within its border.
	return m.styles.Panel.Width(m.width).Height(m.height).Render(body)
}

// content builds the panel body.
func (m detailModel) content() string {
	b := m.book
	if b == nil {
		return ""
	}
	w := m.vp.Width()

	var sections []string

	if cover := m.cover(); cover != "" {
		sections = append(sections, cover)
	}

	// Title and author, wrapped rather than truncated: this is the one place
	// in the UI that shows a long title in full.
	head := m.styles.DetailTitle.Width(w).Render(b.DisplayTitle())
	if a := b.DisplayAuthor(); a != "" {
		head += "\n" + m.styles.DetailAuthor.Width(w).Render(a)
	}
	if b.Series != "" {
		series := b.Series
		if b.SeriesIndex != 0 {
			series += " #" + strconv.FormatFloat(b.SeriesIndex, 'f', -1, 64)
		}
		head += "\n" + m.styles.Accent.Width(w).Render(series)
	}
	sections = append(sections, head)

	if m.hasRead {
		sections = append(sections, m.readingProgress())
	}
	if s := m.syncLine(); s != "" {
		sections = append(sections, s)
	}
	if len(b.Tags) > 0 {
		sections = append(sections, m.tagChips(w))
	}

	sections = append(sections, m.fields())

	// The path last and dimmest. It is the answer to "which file is this",
	// which is asked rarely but is the only thing that resolves an ambiguity
	// between two books with the same title.
	sections = append(sections, m.styles.Subtle.Width(w).Render(b.Path))

	return strings.Join(sections, "\n\n")
}

// readingProgress draws the position bar.
func (m detailModel) readingProgress() string {
	label := m.styles.StatLabel.Render("READING")
	pct := kosync.FormatPercent(m.readPct)
	line := label + "  " + m.styles.StatValue.Render(pct)
	var from []string
	if m.reading.device != "" {
		from = append(from, m.reading.device)
	}
	if when := relativeTime(m.reading.updated, m.now()); when != "" {
		from = append(from, when)
	}
	if len(from) > 0 {
		line += "  " + m.styles.Subtle.Render(strings.Join(from, " · "))
	}
	return line + "\n" + m.bar.ViewAs(clampFloat(m.readPct/100, 0, 1))
}

// syncLine says where this book stands against the device, in words.
//
// The table shows the same thing as a glyph, which is right for a column and
// useless the first time you see it. Here there is room to say what it means.
func (m detailModel) syncLine() string {
	var text string
	switch m.syncGlyph {
	case GlyphSynced:
		text = "on the device, up to date"
	case GlyphPending:
		text = "needs upload"
	case GlyphAbsent:
		text = "not on the device"
	case GlyphOrphan:
		text = "on the device, not placed by shelf"
	default:
		return ""
	}
	return m.styles.GlyphStyle(m.syncGlyph).Render(m.syncGlyph) + " " +
		m.styles.Subtle.Render(text)
}

// tagChips renders tags as padded chips, wrapping at the panel width.
func (m detailModel) tagChips(width int) string {
	var lines []string
	var line string

	for _, t := range m.book.Tags {
		chip := m.styles.Chip.Render(t)
		switch {
		case line == "":
			line = chip
		case lipgloss.Width(line)+1+lipgloss.Width(chip) <= width:
			line += " " + chip
		default:
			lines = append(lines, line)
			line = chip
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// fields is the label/value block.
func (m detailModel) fields() string {
	b := m.book

	rows := [][2]string{
		{"FORMAT", strings.ToUpper(string(b.Format))},
		{"SIZE", humanSize(b.Size)},
	}
	if b.AddedUnix > 0 {
		rows = append(rows, [2]string{"ADDED", time.Unix(b.AddedUnix, 0).Format("2006-01-02")})
	}
	if m.genre != "" {
		rows = append(rows, [2]string{"GENRE", m.genre})
	}
	if b.Language != "" {
		rows = append(rows, [2]string{"LANGUAGE", b.Language})
	}
	if b.Publisher != "" {
		rows = append(rows, [2]string{"PUBLISHER", b.Publisher})
	}
	if b.PubDate != "" {
		rows = append(rows, [2]string{"PUBLISHED", b.PubDate})
	}
	for _, scheme := range []string{"isbn", "asin", "doi"} {
		if v := b.Identifiers[scheme]; v != "" {
			rows = append(rows, [2]string{strings.ToUpper(scheme), v})
		}
	}

	labelWidth := 0
	for _, r := range rows {
		labelWidth = max(labelWidth, lipgloss.Width(r[0]))
	}
	valueWidth := max(1, m.vp.Width()-labelWidth-2)

	var out []string
	for _, r := range rows {
		out = append(out,
			m.styles.StatLabel.Render(pad(r[0], labelWidth))+"  "+
				m.styles.StatValue.Render(truncateWidth(r[1], valueWidth)))
	}
	return strings.Join(out, "\n")
}

// cover renders the cover art, cached.
//
// Returns empty when the book has no cover or the terminal cannot draw one, and
// the panel simply starts at the title — an empty box where a cover should be
// looks like a failure, whereas no box looks like a book without a cover.
func (m detailModel) cover() string {
	b := m.book
	if !b.HasCover() || m.graphics == GraphicsNone {
		return ""
	}
	// Not fetched yet: draw nothing now and let the arrival redraw. Nothing
	// is cached, so the art appears as soon as its bytes do.
	data := m.art[b.SHA256]
	if len(data) == 0 {
		return ""
	}

	cols := min(m.vp.Width(), 20)
	rows := cols / 2
	if cols < 6 || rows < 3 {
		return ""
	}

	key := fmt.Sprintf("%s/%dx%d", b.SHA256, cols, rows)
	if cached, ok := m.covers[key]; ok {
		return cached
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		m.covers[key] = ""
		return ""
	}

	out := RenderCover(img, m.graphics, cols, rows)
	m.covers[key] = out
	return out
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// relativeTime renders when a reading position was synced, as a short age.
func relativeTime(unix int64, now time.Time) string {
	if unix <= 0 {
		return ""
	}
	d := now.Sub(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return time.Unix(unix, 0).Format("2006-01-02")
	}
}
