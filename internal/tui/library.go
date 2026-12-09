package tui

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/sroberts/shelf/internal/ai"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
	syncpkg "github.com/sroberts/shelf/internal/sync"
	"github.com/sroberts/shelf/internal/syncrun"
)

// libraryModel is the book table: the default screen and the place a push
// workflow starts.
type libraryModel struct {
	app    *App
	keys   KeyMap
	styles Styles

	books  []*library.Book
	cursor int
	offset int

	// selected holds book paths rather than indices, so a filter change does
	// not silently reassign what the user picked.
	selected map[string]bool

	// visual-mode range selection
	visual      bool
	visualStart int

	filter    textinput.Model
	filtering bool
	query     string

	// syncState maps a book path to a glyph for the active device.
	syncState map[string]string

	// readPct maps a book path to its read percentage, when progress sync is
	// configured and something has been recorded. reading has the rest of
	// that record, for the detail panel.
	readPct map[string]float64
	reading map[string]readingInfo

	// genres maps a book's SHA-256 to its AI-assigned genre. Empty unless
	// shelf serve has classified books with Outpost's model.
	genres map[string]string

	// action is the open book-action overlay, nil the rest of the time.
	action *bookAction

	// detail is the right-hand panel. It holds no state the table does not
	// already have; it is fed on every cursor move.
	detail detailModel

	width, height int
	loading       bool
}

func newLibraryModel(app *App, keys KeyMap, styles Styles) libraryModel {
	ti := textinput.New()
	ti.Prompt = "/"
	ti.Placeholder = "title, author:…, tag:…, and/or/not"
	ti.CharLimit = 200

	m := libraryModel{
		app:       app,
		keys:      keys,
		selected:  map[string]bool{},
		syncState: map[string]string{},
		readPct:   map[string]float64{},
		reading:   map[string]readingInfo{},
		genres:    map[string]string{},
		filter:    ti,
		detail:    newDetailModel(styles, GraphicsNone),
		loading:   true,
	}
	m.setStyles(styles)
	return m
}

// setStyles applies a theme to the screen and everything it owns. It is called
// again once the terminal reports its background, so it must restyle the
// filter box and the detail panel rather than only recording the value.
func (m *libraryModel) setStyles(styles Styles) {
	m.styles = styles
	m.detail.setStyles(styles)

	ts := textinput.DefaultStyles(styles.Dark)
	for _, state := range []*textinput.StyleState{&ts.Focused, &ts.Blurred} {
		state.Prompt = styles.Accent
		state.Text = styles.StatValue
	}
	m.filter.SetStyles(ts)
}

// Messages produced by this screen.
type (
	booksLoadedMsg struct {
		books []*library.Book
		query string
	}
	syncStateMsg struct{ state map[string]string }
	readPctMsg   struct {
		pct     map[string]float64
		reading map[string]readingInfo
	}
	genresMsg struct{ genres map[string]string }
)

// readingInfo is where a reading position came from.
type readingInfo struct {
	device  string
	updated int64
}

// loadProgress reads reading percentages from the kosync store.
//
// Off the UI thread like every other read, and silent on failure: no configured
// user, or no store yet, simply means no column. That is the normal state
// before anyone sets up sync and is not worth an error banner.
func (m libraryModel) loadProgress() tea.Cmd {
	cfg := m.app.Config
	books := m.books

	return func() tea.Msg {
		out := map[string]float64{}
		info := map[string]readingInfo{}
		if cfg.Kosync.User == "" {
			return readPctMsg{out, info}
		}

		store, err := kosync.OpenStore(cfg.Paths.ProgressFile())
		if err != nil {
			return readPctMsg{out, info}
		}
		defer store.Close()

		byDoc, err := store.AllProgress(cfg.Kosync.User)
		if err != nil {
			return readPctMsg{out, info}
		}
		// Joined through the sync manifests too: the reader reports progress
		// under the id of the bytes it was sent, which for an optimized or
		// converted book is not the library file's.
		pos := kosync.Positions{ByDoc: byDoc, Aliases: syncrun.DocAliases(cfg)}
		for _, b := range books {
			if p, ok := pos.For(b.DocID, b.Path); ok {
				out[b.Path] = p.Percentage * 100
				info[b.Path] = readingInfo{device: p.Device, updated: p.Timestamp}
			}
		}
		return readPctMsg{out, info}
	}
}

// loadGenres reads AI genres from ai.db, when it exists. Never creates it: the
// TUI is not what classifies books, and an empty store it made would look like
// one shelf serve had written.
func (m libraryModel) loadGenres() tea.Cmd {
	file := m.app.Config.Paths.AIFile()
	return func() tea.Msg {
		if _, err := os.Stat(file); err != nil {
			return genresMsg{}
		}
		store, err := ai.OpenStore(file)
		if err != nil {
			return genresMsg{}
		}
		defer store.Close()
		g, err := store.Genres()
		if err != nil {
			return genresMsg{}
		}
		return genresMsg{g}
	}
}

// load queries the index. Runs as a tea.Cmd so a large library cannot stall
// the display.
func (m libraryModel) load(ctx context.Context) tea.Cmd {
	query := m.query
	return func() tea.Msg {
		books, err := m.app.DB.Search(query, library.SearchOptions{})
		if err != nil {
			return errMsg{err}
		}
		return booksLoadedMsg{books: books, query: query}
	}
}

// computeSyncState derives the per-book glyph from the device manifest.
//
// This reads only local state (the manifest shelf saved after the last sync),
// so it is cheap and works with the device asleep. It reports what shelf
// believes, which is the useful thing to show before a sync confirms it.
func (m libraryModel) computeSyncState() tea.Cmd {
	cfg := m.app.Config
	books := m.books

	return func() tea.Msg {
		state := map[string]string{}
		if len(cfg.Devices) == 0 {
			return syncStateMsg{state}
		}

		dev := cfg.Devices[0]
		manifest, err := syncpkg.LoadManifest(
			cfg.Paths.DeviceStateFile(dev.Nickname), dev.Nickname, dev.Root)
		if err != nil {
			return syncStateMsg{state}
		}

		byLocal := manifest.ByLocalPath()
		for _, b := range books {
			entry, ok := byLocal[b.Path]
			switch {
			case !ok:
				state[b.Path] = GlyphAbsent
			case entry.SHA256 != b.SHA256:
				state[b.Path] = GlyphPending
			default:
				state[b.Path] = GlyphSynced
			}
		}
		return syncStateMsg{state}
	}
}

func (m libraryModel) capturing() bool { return m.filtering || m.action != nil }

// setSize takes a pointer receiver deliberately: Bubble Tea child models are
// held by value, so a value receiver here would update a copy and the screen
// would silently keep whatever size it started with (zero).
func (m *libraryModel) setSize(w, h int) {
	m.width, m.height = w, h
	m.filter.SetWidth(max(10, w-4))

	dw := 0
	if m.detail.visible {
		dw = detailWidth(w)
	}
	m.detail.setSize(dw, m.tableHeight())
}

// tableWidth is what the book table gets once the panel has taken its share.
func (m libraryModel) tableWidth() int {
	if w := m.detail.width; w > 0 {
		// One column of gutter between the table and the panel border.
		return max(20, m.width-w-1)
	}
	return m.width
}

// tableHeight is the rows area, below the filter line.
func (m libraryModel) tableHeight() int {
	return max(3, m.height-1)
}

// syncCursor keeps the detail panel pointed at the row under the cursor.
func (m *libraryModel) syncCursor() {
	b := m.current()
	if b == nil {
		m.detail.setBook(nil, "", 0, false)
		return
	}
	pct, ok := m.readPct[b.Path]
	m.detail.setBook(b, m.syncState[b.Path], pct, ok)
	m.detail.setExtra(m.reading[b.Path], m.genres[b.SHA256])
}

func (m libraryModel) Update(ctx context.Context, msg tea.Msg) (libraryModel, tea.Cmd) {
	m, cmd := m.update(ctx, msg)
	// Whatever moved the cursor, the panel may now show a book whose cover it
	// does not hold. Checking once here covers every path that calls
	// syncCursor without threading a command back through each of them.
	if load := m.loadCover(); load != nil {
		cmd = tea.Batch(cmd, load)
	}
	return m, cmd
}

// loadCover fetches the cover of the book in the detail panel, when the panel
// will draw one and does not have it. A listing carries no cover bytes, so this
// is a small read for one row, run as a command like every other index read.
func (m libraryModel) loadCover() tea.Cmd {
	b, ok := m.detail.wantCover()
	if !ok {
		return nil
	}
	m.detail.pending[b.SHA256] = true
	db, id, sum := m.app.DB, b.ID, b.SHA256
	return func() tea.Msg {
		img, _, err := db.Cover(id)
		if err != nil {
			img = nil
		}
		return coverLoadedMsg{sum: sum, img: img}
	}
}

func (m libraryModel) update(ctx context.Context, msg tea.Msg) (libraryModel, tea.Cmd) {
	switch msg := msg.(type) {
	case coverLoadedMsg:
		m.detail.coverArrived(msg)
		return m, nil

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.filter.SetWidth(msg.Width - 4)
		return m, nil

	case booksLoadedMsg:
		m.books = msg.books
		m.loading = false
		if m.cursor >= len(m.books) {
			m.cursor = max(0, len(m.books)-1)
		}
		m.syncCursor()
		return m, tea.Batch(m.computeSyncState(), m.loadProgress(), m.loadGenres())

	case syncStateMsg:
		m.syncState = msg.state
		m.syncCursor()
		return m, nil

	case readPctMsg:
		m.readPct = msg.pct
		m.reading = msg.reading
		m.syncCursor()
		return m, nil

	case genresMsg:
		m.genres = msg.genres
		m.syncCursor()
		return m, nil

	case shelvesForMsg:
		if msg.err != nil {
			return m, reportErr(msg.err)
		}
		if msg.kind == actRemoveShelf && len(msg.shelves) == 0 {
			return m, setStatus("no manual shelf holds %s", countBooks(len(msg.books)))
		}
		m.action = newShelfPicker(msg.kind, msg.books, msg.shelves, m.styles)
		return m, textinput.Blink

	case actionDoneMsg:
		if m.action == nil {
			return m, nil
		}
		if msg.err != nil {
			m.action.busy = false
			// A form stays open so nothing typed is lost; a confirmation has
			// nothing to keep and closes with the error on the status line.
			if len(m.action.inputs) > 0 {
				m.action.err = msg.err.Error()
				return m, nil
			}
			m.action = nil
			return m, reportErr(msg.err)
		}
		// Selection is by path, and a delete or import changes which paths
		// exist; clearing it means no action can act on a book that is gone.
		if m.action.kind == actDelete {
			m.selected = map[string]bool{}
		}
		m.action = nil
		m.loading = true
		status := msg.status
		return m, func() tea.Msg { return libraryChangedMsg{status: status} }

	case tea.KeyPressMsg:
		if m.action != nil {
			return m.updateAction(msg)
		}
		if m.filtering {
			return m.updateFilter(ctx, msg)
		}
		return m.updateNormal(ctx, msg)

	default:
		// Cursor blinks and other input-internal messages.
		if m.action != nil && len(m.action.inputs) > 0 {
			var cmd tea.Cmd
			a := m.action
			a.inputs[a.focus], cmd = a.inputs[a.focus].Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m libraryModel) updateFilter(ctx context.Context, msg tea.KeyPressMsg) (libraryModel, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.filtering = false
		m.query = m.filter.Value()
		m.filter.Blur()
		m.cursor, m.offset = 0, 0
		m.loading = true
		return m, m.load(ctx)

	case "esc":
		m.filtering = false
		m.filter.SetValue(m.query)
		m.filter.Blur()
		return m, nil
	}

	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	return m, cmd
}

func (m libraryModel) updateNormal(ctx context.Context, msg tea.KeyPressMsg) (libraryModel, tea.Cmd) {
	if next, cmd, ok := m.startAction(msg); ok {
		return next, cmd
	}
	switch {
	case key.Matches(msg, m.keys.Detail):
		m.detail.visible = !m.detail.visible
		m.setSize(m.width, m.height)
		m.syncCursor()
		if m.detail.visible {
			return m, setStatus("details shown — i to hide")
		}
		return m, setStatus("details hidden — i to show")

	case key.Matches(msg, m.keys.DetailUp), key.Matches(msg, m.keys.DetailDown):
		var cmd tea.Cmd
		m.detail, cmd = m.detail.Update(msg)
		return m, cmd

	case key.Matches(msg, m.keys.Filter):
		m.filtering = true
		m.filter.Focus()
		return m, textinput.Blink

	case key.Matches(msg, m.keys.Up):
		m.moveCursor(-1)
	case key.Matches(msg, m.keys.Down):
		m.moveCursor(1)
	case key.Matches(msg, m.keys.Top):
		m.cursor = 0
		m.extendVisual()
	case key.Matches(msg, m.keys.Bottom):
		m.cursor = max(0, len(m.books)-1)
		m.extendVisual()
	case key.Matches(msg, m.keys.PageUp):
		m.moveCursor(-m.visibleRows())
	case key.Matches(msg, m.keys.PageDown):
		m.moveCursor(m.visibleRows())

	case key.Matches(msg, m.keys.Select):
		if b := m.current(); b != nil {
			m.selected[b.Path] = !m.selected[b.Path]
			if !m.selected[b.Path] {
				delete(m.selected, b.Path)
			}
			m.moveCursor(1)
		}

	case key.Matches(msg, m.keys.VisualSel):
		m.visual = !m.visual
		if m.visual {
			m.visualStart = m.cursor
			m.extendVisual()
		}

	case key.Matches(msg, m.keys.SelectAll):
		for _, b := range m.books {
			m.selected[b.Path] = true
		}

	case key.Matches(msg, m.keys.ClearSel):
		m.selected = map[string]bool{}
		m.visual = false

	case key.Matches(msg, m.keys.Refresh):
		m.loading = true
		return m, tea.Batch(m.load(ctx), setStatus("reloading library…"))

	case key.Matches(msg, m.keys.Sync):
		books := m.selectedBooks()
		if len(books) == 0 {
			if b := m.current(); b != nil {
				books = []*library.Book{b}
			}
		}
		if len(books) == 0 {
			return m, setStatus("nothing selected")
		}
		return m, requestSync(books)

	case key.Matches(msg, m.keys.SyncAll):
		if len(m.books) == 0 {
			return m, setStatus("library is empty")
		}
		return m, requestSync(m.books)
	}
	return m, nil
}

// requestSync hands a book set to the sync screen and focuses it.
func requestSync(books []*library.Book) tea.Cmd {
	return tea.Batch(
		func() tea.Msg { return planRequestMsg{books: books} },
		func() tea.Msg { return switchScreenMsg(ScreenSync) },
	)
}

func (m *libraryModel) moveCursor(delta int) {
	if len(m.books) == 0 {
		return
	}
	m.cursor = clamp(m.cursor+delta, 0, len(m.books)-1)
	m.extendVisual()

	// Keep the cursor inside the viewport.
	rows := m.visibleRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
	if m.offset < 0 {
		m.offset = 0
	}

	m.syncCursor()
}

// extendVisual keeps the visual range in step with the cursor.
func (m *libraryModel) extendVisual() {
	if !m.visual {
		return
	}
	lo, hi := m.visualStart, m.cursor
	if lo > hi {
		lo, hi = hi, lo
	}
	for i := lo; i <= hi && i < len(m.books); i++ {
		m.selected[m.books[i].Path] = true
	}
}

func (m libraryModel) current() *library.Book {
	if m.cursor < 0 || m.cursor >= len(m.books) {
		return nil
	}
	return m.books[m.cursor]
}

// selectedBooks returns the selection in table order.
func (m libraryModel) selectedBooks() []*library.Book {
	var out []*library.Book
	for _, b := range m.books {
		if m.selected[b.Path] {
			out = append(out, b)
		}
	}
	return out
}

func (m libraryModel) visibleRows() int {
	rows := m.tableHeight() - 2 // column header and its rule
	if rows < 1 {
		return 1
	}
	return rows
}

func (m libraryModel) hint() string {
	if m.action != nil {
		return m.action.hint()
	}
	if m.filtering {
		return "enter to apply the filter, esc to cancel"
	}
	n := len(m.selected)
	switch {
	case m.loading:
		return "loading…"
	case len(m.books) == 0 && m.query != "":
		return fmt.Sprintf("no books match %q — / to change the filter", m.query)
	case len(m.books) == 0:
		return "library is empty — I to import a file, or run 'shelf scan'"
	case n > 0:
		return fmt.Sprintf("%d selected — s to sync, + / - shelves, A to clear", n)
	default:
		return fmt.Sprintf("%d books — space to select, s to sync, e to edit, / to filter, ? for more", len(m.books))
	}
}

func (m libraryModel) View() string {
	if m.action != nil {
		return m.actionView()
	}
	table := m.tableView()

	panel := m.detail.View()
	if panel == "" {
		return table
	}

	// The panel is a fixed-width column beside the table rather than an overlay,
	// so nothing the table shows is ever hidden behind it.
	return lipgloss.JoinHorizontal(lipgloss.Top, table, " ", panel)
}

// tableView renders the filter line and the book rows.
func (m libraryModel) tableView() string {
	width := m.tableWidth()
	var b strings.Builder

	switch {
	case m.filtering:
		b.WriteString(m.filter.View())
	case m.query != "":
		b.WriteString(m.styles.Accent.Render("/" + m.query))
		if n := len(m.books); n > 0 {
			b.WriteString(m.styles.Subtle.Render(fmt.Sprintf("  %d matching", n)))
		}
	default:
		b.WriteString(m.styles.Subtle.Render("/ to filter"))
	}
	b.WriteString("\n")

	if m.loading {
		b.WriteString(m.styles.Subtle.Render("loading…"))
		return b.String()
	}
	if len(m.books) == 0 {
		b.WriteString(m.styles.Subtle.Render("no books"))
		return b.String()
	}

	cols := m.columns()
	b.WriteString(m.styles.Header.Width(width).Render(
		m.renderRow(cols, "", "TITLE", "AUTHOR", "SERIES", "SIZE", "READ")))
	b.WriteString("\n")

	rows := m.visibleRows()
	end := min(m.offset+rows, len(m.books))

	for i := m.offset; i < end; i++ {
		book := m.books[i]

		glyph := m.syncState[book.Path]
		if glyph == "" {
			glyph = GlyphUnknown
		}

		marker := " "
		if m.selected[book.Path] {
			marker = "✓"
		}

		series := book.Series
		if series != "" && book.SeriesIndex != 0 {
			series = fmt.Sprintf("%s #%s", series,
				strconv.FormatFloat(book.SeriesIndex, 'f', -1, 64))
		}

		read := ""
		if pct, ok := m.readPct[book.Path]; ok {
			read = kosync.FormatPercent(pct)
		}

		line := m.renderRow(cols,
			m.styles.GlyphStyle(glyph).Render(glyph)+marker,
			book.DisplayTitle(), book.DisplayAuthor(), series, humanSize(book.Size), read)

		// Styled to the full table width so the cursor highlight reads as a
		// bar across the row rather than stopping at the last character.
		switch {
		case i == m.cursor:
			line = m.styles.Cursor.Width(width).Render(line)
		case m.selected[book.Path]:
			line = m.styles.Selected.Width(width).Render(line)
		}
		b.WriteString(line)
		if i < end-1 {
			b.WriteString("\n")
		}
	}

	return b.String()
}

// columns computes column widths for the current terminal width.
func (m libraryModel) columns() []int {
	// state(2) title author series size [read]
	avail := m.tableWidth() - 2 - 4 // glyph+marker, gutters
	if avail < 30 {
		avail = 30
	}

	// The read column costs horizontal space, so it only exists when progress
	// has actually been recorded.
	read := 0
	if len(m.readPct) > 0 {
		read = 5
		avail -= read + 1
	}

	size := 9
	series := avail * 20 / 100
	author := avail * 25 / 100
	title := avail - size - series - author

	if series < 8 {
		series = 0
	}
	if author < 10 {
		author = 10
	}
	if title < 12 {
		title = 12
	}
	return []int{2, title, author, series, size, read}
}

func (m libraryModel) renderRow(cols []int, state, title, author, series, size, read string) string {
	cells := []string{
		pad(state, cols[0]),
		pad(title, cols[1]),
		pad(author, cols[2]),
	}
	if cols[3] > 0 {
		cells = append(cells, pad(series, cols[3]))
	}
	cells = append(cells, padLeft(size, cols[4]))
	if cols[5] > 0 {
		cells = append(cells, padLeft(read, cols[5]))
	}
	return strings.Join(cells, " ")
}

// displayWidth measures a string in terminal cells, so a wide rune counts as
// two. Byte or rune length would misalign every column containing CJK text.
func displayWidth(s string) int { return lipgloss.Width(s) }

// pad truncates or pads a cell to width, counting display cells rather than
// bytes so CJK titles do not break the column alignment.
func pad(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := displayWidth(s)
	if w == width {
		return s
	}
	if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return truncateWidth(s, width)
}

func padLeft(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := displayWidth(s)
	if w >= width {
		return truncateWidth(s, width)
	}
	return strings.Repeat(" ", width-w) + s
}

// truncateWidth cuts a string to a display width, appending an ellipsis. It
// measures with lipgloss.Width so wide runes count as two cells.
func truncateWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}

	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := displayWidth(string(r))
		if used+rw > width-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return b.String() + "…"
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// humanSize formats a byte count.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
