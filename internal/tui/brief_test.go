package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/sroberts/shelf/internal/api"
	"github.com/sroberts/shelf/internal/kosync"
)

func briefApp(t *testing.T) *App {
	t.Helper()
	app := testApp(t)
	app.Config.File = filepath.Join(t.TempDir(), "config.toml")
	store, err := kosync.OpenStore(filepath.Join(t.TempDir(), "progress.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.CreateUser("x4", kosync.PasswordKey("pw")); err != nil {
		t.Fatal(err)
	}
	app.Brief = api.NewBriefService(context.Background(), &api.Service{DB: app.DB, Deliveries: store}, app.Config, app.Config.File)
	app.Brief.Now = func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(app.Brief.Wait)
	return app
}

func openBrief(t *testing.T, app *App) Model {
	t.Helper()
	m, _ := press(t, New(context.Background(), app), tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = press(t, m, tea.KeyPressMsg{Code: '4', Text: "4"})
	m, _ = press(t, m, m.brief.load()())
	return m
}

func TestBriefScreenChangesTheSettings(t *testing.T) {
	app := briefApp(t)
	m := openBrief(t, app)
	assertGolden(t, "brief_off", m.render())

	m, _ = press(t, m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if m.brief.form == nil {
		t.Fatal("e did not open the form")
	}
	// A bad time is refused in the form, and nothing is written.
	m = typeText(t, m, "quarter past")
	if m.quitting {
		t.Fatal("typing q into the form quit the program")
	}
	m, save := press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = press(t, m, save())
	if m.brief.form == nil || !strings.Contains(m.brief.form.err, "24-hour") {
		t.Fatalf("a bad time was not refused: %+v", m.brief.form)
	}
	if _, err := os.Stat(app.Config.File); !os.IsNotExist(err) {
		t.Errorf("a refused change wrote the config: %v", err)
	}

	m.brief.form.inputs[0].SetValue("5:30")
	m, save = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = press(t, m, save())
	if m.brief.form != nil {
		t.Fatalf("form still open: %q", m.brief.form.err)
	}
	data, err := os.ReadFile(app.Config.File)
	if err != nil || !strings.Contains(string(data), `time = "05:30"`) {
		t.Errorf("config = %q, %v", data, err)
	}
	m.status = ""
	assertGolden(t, "brief_on", m.render())
}

func TestBriefScreenBuildsNow(t *testing.T) {
	m := openBrief(t, briefApp(t))
	m, build := press(t, m, tea.KeyPressMsg{Code: 'b', Text: "b"})
	if !m.brief.building || build == nil {
		t.Fatal("b did not start a build")
	}
	next := settle(t, m, build, 0).(Model)
	if next.brief.building || !strings.Contains(next.status, "no new mail") {
		t.Errorf("after the build: building %v, status %q", next.brief.building, next.status)
	}
}

func TestBriefScreenWithoutTheService(t *testing.T) {
	m, _ := press(t, New(context.Background(), testApp(t)), tea.WindowSizeMsg{Width: 120, Height: 30})
	for _, k := range "4ebr" {
		m, _ = press(t, m, tea.KeyPressMsg{Code: k, Text: string(k)})
	}
	if !strings.Contains(m.render(), "not available") {
		t.Error("the screen does not say the brief is unavailable")
	}
}
