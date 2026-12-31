package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/sroberts/shelf/internal/api"
)

// briefModel is the Brief screen: the morning brief's settings, a form to
// change them, and a key to build today's now.
type briefModel struct {
	app    *App
	keys   KeyMap
	styles Styles

	status   *api.BriefStatus
	err      error
	building bool
	form     *briefForm // open while editing
}

type (
	briefLoadedMsg struct {
		status *api.BriefStatus
		err    error
	}
	briefSavedMsg struct {
		status *api.BriefStatus
		err    error
	}
	briefBuiltMsg struct {
		res *api.BriefBuild
		err error
	}
)

func newBriefModel(app *App, keys KeyMap, styles Styles) briefModel {
	return briefModel{app: app, keys: keys, styles: styles}
}

func (m *briefModel) setStyles(styles Styles) {
	m.styles = styles
	if m.form != nil {
		m.form.setStyles(styles)
	}
}

// capturing: while the form is open, keys are text rather than commands.
func (m briefModel) capturing() bool { return m.form != nil }

func (m briefModel) load() tea.Cmd {
	bs := m.app.Brief
	if bs == nil {
		return nil
	}
	return func() tea.Msg {
		st, err := bs.Status()
		return briefLoadedMsg{st, err}
	}
}

func (m briefModel) Update(ctx context.Context, msg tea.Msg) (briefModel, tea.Cmd) {
	switch msg := msg.(type) {
	case briefLoadedMsg:
		m.status, m.err = msg.status, msg.err
		return m, nil

	case briefSavedMsg:
		if msg.err != nil {
			if m.form != nil {
				m.form.saving = false
				m.form.err = plainError(msg.err)
			}
			return m, nil
		}
		m.form, m.status, m.err = nil, msg.status, nil
		return m, setStatus("morning brief settings saved to %s", m.app.Config.File)

	case briefBuiltMsg:
		m.building = false
		if msg.err != nil {
			return m, tea.Batch(m.load(), reportErr(fmt.Errorf("%s", plainError(msg.err))))
		}
		// A new brief is a new book, so the library table is reloaded too.
		text := describeBuild(msg.res)
		return m, tea.Batch(m.load(), func() tea.Msg { return libraryChangedMsg{status: text} })

	case tea.KeyPressMsg:
		if m.form != nil {
			return m.updateForm(msg)
		}
		if m.app.Brief == nil {
			return m, nil
		}
		switch {
		case key.Matches(msg, m.keys.Refresh):
			return m, m.load()
		case key.Matches(msg, m.keys.Edit):
			if m.status == nil {
				return m, nil
			}
			m.form = newBriefForm(m.styles, *m.status)
			return m, textinput.Blink
		case key.Matches(msg, m.keys.BuildBrief):
			if m.building {
				return m, nil
			}
			m.building = true
			bs := m.app.Brief
			return m, func() tea.Msg {
				res, err := bs.Build(ctx, api.BriefOptions{})
				return briefBuiltMsg{res, err}
			}
		}

	default:
		// Cursor blinks and other input-internal messages.
		if m.form != nil {
			var cmd tea.Cmd
			m.form.inputs[m.form.focus], cmd = m.form.inputs[m.form.focus].Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m briefModel) updateForm(msg tea.KeyPressMsg) (briefModel, tea.Cmd) {
	f := m.form
	if f.saving {
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.form = nil
		return m, setStatus("brief settings not changed")
	case "tab", "down":
		return m, f.move(1)
	case "shift+tab", "up":
		return m, f.move(-1)
	case "enter":
		patch := f.patch()
		if patch == (api.BriefPatch{}) {
			m.form = nil
			return m, setStatus("brief settings not changed")
		}
		f.err, f.saving = "", true
		bs := m.app.Brief
		return m, func() tea.Msg {
			st, err := bs.Update(patch)
			return briefSavedMsg{st, err}
		}
	}
	var cmd tea.Cmd
	f.inputs[f.focus], cmd = f.inputs[f.focus].Update(msg)
	f.err = ""
	return m, cmd
}

func (m briefModel) hint() string {
	switch {
	case m.app.Brief == nil:
		return ""
	case m.form != nil:
		return "tab to move between fields, enter to save, esc to cancel"
	case m.building:
		return "building today's brief…"
	default:
		return "e to change the settings, b to build today's brief now"
	}
}

func (m briefModel) View() string {
	switch {
	case m.app.Brief == nil:
		return m.styles.Subtle.Render("The morning brief is not available.")
	case m.form != nil:
		return m.form.View(m.styles)
	case m.err != nil:
		return m.styles.Error.Render(m.err.Error())
	case m.status == nil:
		return m.styles.Subtle.Render("reading settings…")
	}
	st := m.status

	var b strings.Builder
	b.WriteString(m.styles.Title.Render("Morning brief") + "\n")
	b.WriteString(m.styles.Subtle.Render("One book a day from the mail shelf imported, queued for the reader.") + "\n\n")

	row := func(label, value, empty string) {
		shown := m.styles.StatValue.Render(value)
		if value == "" {
			shown = m.styles.Subtle.Render(empty)
		}
		fmt.Fprintf(&b, "  %s  %s\n", m.styles.StatLabel.Render(fmt.Sprintf("%-8s", label)), shown)
	}
	row("time", st.Time, "off")
	row("timezone", st.Timezone, "this machine's")
	account := st.Account
	if account == "" && st.DeliversTo != "" {
		account = st.DeliversTo + " (default)"
	}
	row("account", account, "none")
	row("title", st.Title, "")
	row("lookback", st.Lookback, "")

	b.WriteString("\n")
	if st.NextRun != 0 {
		b.WriteString("  Next: " + time.Unix(st.NextRun, 0).Format("Mon 2 Jan 15:04") +
			m.styles.Subtle.Render(", while shelf serve is running") + "\n")
	}
	if st.Problem != "" {
		b.WriteString("  " + m.styles.Warning.Render(st.Problem) + "\n")
	}
	if m.building {
		b.WriteString("  " + m.styles.Accent.Render("building…") + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// describeBuild says what a build did, for the status line.
func describeBuild(res *api.BriefBuild) string {
	var s string
	switch {
	case res.Path == "":
		return "no new mail, so no brief for " + res.Day
	case res.Existed:
		s = "today's brief was already built"
	default:
		s = fmt.Sprintf("built today's brief from %d issue(s)", res.Items)
	}
	if res.Queued {
		s += ", queued for " + res.Account
	}
	return s
}

// plainError drops the sentinel the API maps to a status code: it is for
// programs, and what follows it is the message.
func plainError(err error) string {
	return strings.TrimPrefix(err.Error(), api.ErrBadRequest.Error()+": ")
}

// briefForm edits the settings.
type briefForm struct {
	was    [5]string
	inputs [5]textinput.Model
	focus  int
	err    string
	saving bool
}

var briefFormLabels = [...]string{"time", "timezone", "account", "title", "lookback"}

func newBriefForm(styles Styles, st api.BriefStatus) *briefForm {
	f := &briefForm{was: [...]string{st.Time, st.Timezone, st.Account, st.Title, st.Lookback}}
	placeholders := [...]string{"05:30, or empty for off", "this machine's", "the default account", "Morning Brief", "24h"}
	for i := range f.inputs {
		ti := textinput.New()
		ti.Prompt = ""
		ti.Placeholder = placeholders[i]
		ti.CharLimit = 200
		ti.SetWidth(40)
		ti.SetValue(f.was[i])
		f.inputs[i] = ti
	}
	f.setStyles(styles)
	f.inputs[f.focus].Focus()
	return f
}

func (f *briefForm) setStyles(styles Styles) {
	ts := textinput.DefaultStyles(styles.Dark)
	ts.Focused.Text = styles.StatValue
	for i := range f.inputs {
		f.inputs[i].SetStyles(ts)
	}
}

func (f *briefForm) move(delta int) tea.Cmd {
	f.inputs[f.focus].Blur()
	f.focus = (f.focus + delta + len(f.inputs)) % len(f.inputs)
	return f.inputs[f.focus].Focus()
}

// patch holds the fields that changed. The rest are left out, so saving does
// not undo a change made elsewhere while the form was open.
func (f *briefForm) patch() api.BriefPatch {
	var vals [5]*string
	for i := range f.inputs {
		if v := strings.TrimSpace(f.inputs[i].Value()); v != f.was[i] {
			vals[i] = &v
		}
	}
	return api.BriefPatch{Time: vals[0], Timezone: vals[1], Account: vals[2], Title: vals[3], Lookback: vals[4]}
}

func (f *briefForm) View(styles Styles) string {
	var b strings.Builder
	b.WriteString(styles.Title.Render("Morning brief settings") + "\n\n")
	for i, in := range f.inputs {
		marker := "  "
		if i == f.focus {
			marker = styles.Accent.Render("▸ ")
		}
		fmt.Fprintf(&b, "%s%s  %s\n", marker, styles.StatLabel.Render(fmt.Sprintf("%-8s", briefFormLabels[i])), in.View())
	}
	b.WriteString("\n")
	switch {
	case f.saving:
		b.WriteString(styles.Subtle.Render("saving…"))
	case f.err != "":
		b.WriteString(styles.Error.Render(f.err))
	default:
		b.WriteString(styles.Subtle.Render("Saved to [brief] in config.toml. A running shelf serve picks it up by itself."))
	}
	return b.String()
}
