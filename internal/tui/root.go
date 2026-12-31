// Package tui is the terminal frontend.
//
// It is a frontend on the same internal API the CLI uses, not a place where
// logic lives: every behaviour here is reachable headless. Two rules keep it
// honest, both from the spec:
//
//   - No blocking I/O in Update. Every device call and every disk scan returns
//     a tea.Cmd, so the display never stalls behind a slow Wi-Fi link.
//   - Nothing writes to stdout or stderr. Those belong to the renderer; logs go
//     to a file under XDG_STATE_HOME.
package tui

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/sroberts/shelf/internal/api"
	"github.com/sroberts/shelf/internal/config"
	"github.com/sroberts/shelf/internal/library"
)

// Screen identifies a top-level view.
type Screen int

const (
	ScreenLibrary Screen = iota
	ScreenDevices
	ScreenSync
	ScreenBrief
)

// screens is the tab order.
var screens = []Screen{ScreenLibrary, ScreenDevices, ScreenSync, ScreenBrief}

func (s Screen) String() string {
	switch s {
	case ScreenLibrary:
		return "Library"
	case ScreenDevices:
		return "Devices"
	case ScreenSync:
		return "Sync"
	case ScreenBrief:
		return "Brief"
	}
	return "?"
}

// App is the shared state the screens read.
type App struct {
	Config *config.Config
	DB     *library.DB
	Log    *slog.Logger
	// Brief sets up and builds the morning brief; nil turns its screen off.
	Brief *api.BriefService
}

// Model is the root tea.Model.
type Model struct {
	app     *App
	keys    KeyMap
	styles  Styles
	help    help.Model
	spinner spinner.Model

	// stats feeds the header. Recomputed after any load rather than per frame.
	stats library.Stats

	screen  Screen
	width   int
	height  int
	ready   bool
	showAll bool // expanded help

	library libraryModel
	devices devicesModel
	sync    syncModel
	brief   briefModel

	// ctx is cancelled on quit. Long-running work watches it, which is what
	// makes "quit waits for the current upload" true rather than aspirational.
	ctx    context.Context
	cancel context.CancelFunc

	status   string
	err      error
	quitting bool
}

// New builds the root model.
func New(ctx context.Context, app *App) Model {
	ctx, cancel := context.WithCancel(ctx)

	keys := DefaultKeyMap()
	// Dark until the terminal says otherwise: Init asks, and the answer
	// restyles everything. Dark is also what Lip Gloss v1 assumed when a
	// terminal did not answer.
	styles := DefaultStyles(true)

	h := help.New()
	h.ShowAll = false

	sp := spinner.New(spinner.WithSpinner(spinner.Dot))

	lib := newLibraryModel(app, keys, styles)
	lib.detail.graphics = DetectGraphics(app.Config.UI.Graphics)

	m := Model{
		app:     app,
		keys:    keys,
		help:    h,
		spinner: sp,
		screen:  ScreenLibrary,
		ctx:     ctx,
		cancel:  cancel,
		library: lib,
		devices: newDevicesModel(app, keys, styles),
		sync:    newSyncModel(app, keys, styles),
		brief:   newBriefModel(app, keys, styles),
	}
	m.setStyles(styles)
	return m
}

// setStyles applies a theme to the root and every screen. Each screen holds
// its own copy, because models are passed by value and cannot share one.
func (m *Model) setStyles(styles Styles) {
	m.styles = styles
	m.help.Styles = help.DefaultStyles(styles.Dark)
	m.spinner.Style = styles.Accent
	m.library.setStyles(styles)
	m.devices.setStyles(styles)
	m.sync.setStyles(styles)
	m.brief.setStyles(styles)
}

// Init starts the initial loads.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		// Asked here, once the program owns the terminal, rather than at
		// package init as Lip Gloss v1 did for every command.
		tea.RequestBackgroundColor,
		m.library.load(m.ctx),
		m.devices.probe(m.ctx),
		m.brief.load(),
		m.loadStats(),
		m.spinner.Tick,
	)
}

// Messages shared across screens.
type (
	// statusMsg sets the status line.
	statusMsg string
	// errMsg reports a failure without tearing the UI down.
	errMsg struct{ err error }
	// switchScreenMsg moves focus, used when a screen hands off to another.
	switchScreenMsg Screen
)

func reportErr(err error) tea.Cmd {
	if err == nil {
		return nil
	}
	return func() tea.Msg { return errMsg{err} }
}

func setStatus(format string, args ...any) tea.Cmd {
	return func() tea.Msg { return statusMsg(fmt.Sprintf(format, args...)) }
}

// Update routes messages. It performs no I/O itself.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		m.help.SetWidth(msg.Width)
		m.propagateSize()
		// A wider window can open the detail panel. The library model
		// fetches covers from its own Update, which a resize never reaches,
		// so ask here or the cover waits for the next key.
		return m, m.library.loadCover()

	case tea.BackgroundColorMsg:
		m.setStyles(DefaultStyles(msg.IsDark()))
		return m, nil

	case statusMsg:
		m.status = string(msg)
		m.err = nil
		return m, nil

	case statsMsg:
		m.stats = msg.stats
		return m, nil

	case libraryChangedMsg:
		// A book action changed the library: reload the table and the
		// header counts, both off the UI thread.
		m.status = msg.status
		m.err = nil
		return m, tea.Batch(m.library.load(m.ctx), m.loadStats())

	case spinner.TickMsg:
		// The spinner animates only while something is actually in flight, so
		// an idle shelf does not redraw the screen ten times a second.
		if !m.sync.running() && !m.library.loading {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case errMsg:
		m.err = msg.err
		m.app.Log.Error("ui error", "err", msg.err)
		return m, nil

	case switchScreenMsg:
		m.screen = Screen(msg)
		return m, nil

	case tea.KeyPressMsg:
		// A screen that is capturing text input (the filter box, a
		// confirmation prompt) gets first refusal on every key, or typing "q"
		// into a search would quit the program.
		if m.captureKeys() {
			return m.routeToScreen(msg)
		}

		switch {
		case key.Matches(msg, m.keys.Quit):
			return m.beginQuit()

		case key.Matches(msg, m.keys.Help):
			m.showAll = !m.showAll
			m.help.ShowAll = m.showAll
			m.propagateSize()
			return m, nil

		case key.Matches(msg, m.keys.NextScreen):
			m.screen = screens[(m.indexOfScreen()+1)%len(screens)]
			return m, nil

		case key.Matches(msg, m.keys.PrevScreen):
			i := m.indexOfScreen() - 1
			if i < 0 {
				i = len(screens) - 1
			}
			m.screen = screens[i]
			return m, nil

		case key.Matches(msg, m.keys.Library):
			m.screen = ScreenLibrary
			return m, nil
		case key.Matches(msg, m.keys.Devices):
			m.screen = ScreenDevices
			return m, nil
		case key.Matches(msg, m.keys.SyncScreen):
			m.screen = ScreenSync
			return m, nil
		case key.Matches(msg, m.keys.BriefScreen):
			m.screen = ScreenBrief
			return m, nil
		}
	}

	updated, cmd := m.routeToScreen(msg)
	cmds = append(cmds, cmd)
	return updated, tea.Batch(cmds...)
}

// routeToScreen forwards a message to every child, so background results land
// even when their screen is not focused.
func (m Model) routeToScreen(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	// Key messages go only to the focused screen; everything else is broadcast,
	// because a device probe that finishes while the library is showing still
	// has to update the devices model.
	if _, isKey := msg.(tea.KeyMsg); isKey {
		switch m.screen {
		case ScreenLibrary:
			var cmd tea.Cmd
			m.library, cmd = m.library.Update(m.ctx, msg)
			cmds = append(cmds, cmd)
		case ScreenDevices:
			var cmd tea.Cmd
			m.devices, cmd = m.devices.Update(m.ctx, msg)
			cmds = append(cmds, cmd)
		case ScreenSync:
			var cmd tea.Cmd
			m.sync, cmd = m.sync.Update(m.ctx, msg)
			cmds = append(cmds, cmd)
		case ScreenBrief:
			var cmd tea.Cmd
			m.brief, cmd = m.brief.Update(m.ctx, msg)
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)
	}

	var cmd tea.Cmd
	m.library, cmd = m.library.Update(m.ctx, msg)
	cmds = append(cmds, cmd)
	m.devices, cmd = m.devices.Update(m.ctx, msg)
	cmds = append(cmds, cmd)
	m.sync, cmd = m.sync.Update(m.ctx, msg)
	cmds = append(cmds, cmd)
	m.brief, cmd = m.brief.Update(m.ctx, msg)
	cmds = append(cmds, cmd)

	return m, tea.Batch(cmds...)
}

// captureKeys reports whether the focused screen wants raw key input.
func (m Model) captureKeys() bool {
	switch m.screen {
	case ScreenLibrary:
		return m.library.capturing()
	case ScreenDevices:
		return m.devices.capturing()
	case ScreenSync:
		return m.sync.capturing()
	case ScreenBrief:
		return m.brief.capturing()
	}
	return false
}

// beginQuit cancels outstanding work and leaves.
//
// A sync in flight finishes its current file rather than being killed
// mid-upload: the device deletes a partial file on disconnect, so tearing the
// connection down would leave the book absent rather than merely stale.
func (m Model) beginQuit() (tea.Model, tea.Cmd) {
	m.quitting = true

	if m.sync.running() {
		m.cancel()
		m.status = "finishing the current upload, then quitting…"
		return m, m.sync.waitForStop()
	}

	m.cancel()
	return m, tea.Quit
}

func (m Model) indexOfScreen() int {
	for i, s := range screens {
		if s == m.screen {
			return i
		}
	}
	return 0
}

// propagateSize gives each child its content area.
func (m *Model) propagateSize() {
	// Chrome: header (tabs, summary, rule), status line, help.
	helpHeight := 1
	if m.showAll {
		helpHeight = 7
	}
	contentHeight := m.height - 3 - 1 - helpHeight - 1
	if contentHeight < 3 {
		contentHeight = 3
	}
	contentWidth := m.width - 2
	if contentWidth < 20 {
		contentWidth = 20
	}

	m.library.setSize(contentWidth, contentHeight)
	m.devices.setSize(contentWidth, contentHeight)
	m.sync.setSize(contentWidth, contentHeight)
}

// View renders the frame.
//
// The alternate screen and mouse reporting were program options in Bubble Tea
// v1; in v2 every frame declares them.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// render draws the frame's content.
func (m Model) render() string {
	if !m.ready {
		return "loading…"
	}
	if m.quitting && !m.sync.running() {
		return ""
	}

	var b strings.Builder
	b.WriteString(m.header())
	b.WriteString("\n")
	b.WriteString(m.body())
	b.WriteString("\n")
	b.WriteString(m.statusLine())
	b.WriteString("\n")
	b.WriteString(m.styles.Help.Render(m.help.View(m.keys)))

	return m.styles.App.Render(b.String())
}

func (m Model) body() string {
	switch m.screen {
	case ScreenLibrary:
		return m.library.View()
	case ScreenDevices:
		return m.devices.View()
	case ScreenSync:
		return m.sync.View()
	case ScreenBrief:
		return m.brief.View()
	}
	return ""
}

func (m Model) statusLine() string {
	if m.err != nil {
		return m.styles.Error.Render("error: " + m.err.Error())
	}
	if m.status != "" {
		return m.styles.Status.Render(m.status)
	}
	return m.styles.Status.Render(m.contextHint())
}

// contextHint explains what the focused screen expects next.
func (m Model) contextHint() string {
	switch m.screen {
	case ScreenLibrary:
		return m.library.hint()
	case ScreenDevices:
		return m.devices.hint()
	case ScreenSync:
		return m.sync.hint()
	case ScreenBrief:
		return m.brief.hint()
	}
	return ""
}
