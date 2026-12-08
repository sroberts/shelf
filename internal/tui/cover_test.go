package tui

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/sroberts/shelf/internal/library"
)

// A listing carries no cover bytes, so the panel asks for the cover of the
// book under the cursor and draws it once the bytes arrive. Nothing here may
// read the index inside Update: the fetch is a command the loop runs.
func TestDetailFetchesTheCoverOnDemand(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 40, 60))
	for y := range 60 {
		for x := range 40 {
			img.Set(x, y, color.RGBA{R: 160, G: 40, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	b := richBook()
	b.Cover = buf.Bytes()
	app := testApp(t, b)
	// New detects graphics from the terminal running the test. Pin it off so
	// the starting state is the same everywhere, then turn it on below.
	app.Config.UI.Graphics = string(GraphicsNone)

	m := started(t, app)
	if m.library.detail.cover() != "" {
		t.Fatal("drew a cover with graphics off")
	}
	if _, ok := m.library.detail.wantCover(); ok {
		t.Fatal("asked for a cover the panel will not draw")
	}

	m.library.detail.graphics = GraphicsBlocks
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if cmd == nil {
		t.Fatal("the panel did not ask for the cover of the book under the cursor")
	}
	m = runCmd(t, next, cmd).(Model)

	got := m.library.detail.art[b.SHA256]
	if !bytes.Equal(got, buf.Bytes()) {
		t.Fatalf("panel holds %d cover bytes, want the stored %d", len(got), len(buf.Bytes()))
	}
	if m.library.detail.cover() == "" {
		t.Error("the cover arrived but the panel draws none")
	}
	if _, ok := m.library.detail.wantCover(); ok {
		t.Error("the panel asks again for a cover it already holds")
	}
}

// The root handles a resize itself and never passes it to the library model,
// whose Update is where covers are asked for. A resize must ask too, or a
// panel opened by widening the window stays blank until a key is pressed.
func TestResizeFetchesTheCover(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 60)), nil); err != nil {
		t.Fatal(err)
	}
	b := richBook()
	b.Cover = buf.Bytes()
	app := testApp(t, b)
	app.Config.UI.Graphics = string(GraphicsNone)
	m := started(t, app)

	m.library.detail.graphics = GraphicsBlocks
	next, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if cmd == nil {
		t.Fatal("a resize did not ask for the cover the panel now shows")
	}
	m = runCmd(t, next, cmd).(Model)
	if !bytes.Equal(m.library.detail.art[b.SHA256], buf.Bytes()) {
		t.Error("the cover did not arrive after a resize")
	}
}

// A book the listing says has no cover is never fetched.
func TestDetailDoesNotFetchWithoutACover(t *testing.T) {
	app := testApp(t, &library.Book{
		SHA256: "cd", Path: "/lib/bare.epub", Format: library.FormatEPUB, Title: "Bare",
		AddedUnix: goldenAdded,
	})
	m := started(t, app)
	m.library.detail.graphics = GraphicsBlocks
	if _, ok := m.library.detail.wantCover(); ok {
		t.Error("asked for the cover of a book without one")
	}
}
