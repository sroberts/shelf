package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

// readerFixture is a real library with a real progress store, signed in as
// the reader account "reader".
func readerFixture(t *testing.T) (*realFixture, *kosync.Store, *library.Book) {
	t.Helper()
	f := newRealFixture(t)
	store, err := kosync.OpenStore(filepath.Join(t.TempDir(), "progress.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.CreateUser("reader", kosync.PasswordKey("pw")); err != nil {
		t.Fatal(err)
	}
	f.svc.Progress, f.svc.Reader, f.svc.AccountDB = store, store, store
	books, err := f.db.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range books {
		if b.Format == library.FormatEPUB {
			return f, store, b
		}
	}
	t.Fatal("no EPUB in the fixture")
	return nil, nil, nil
}

func TestReadInfoAndResources(t *testing.T) {
	f, _, b := readerFixture(t)
	resp, body := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/read", b.ID), "", "")
	if resp.StatusCode != 200 {
		t.Fatalf("read: %d %s", resp.StatusCode, body)
	}
	var info ReadInfo
	json.Unmarshal(body, &info)
	if info.Format != "epub" || len(info.Spine) == 0 || info.Account != "reader" {
		t.Fatalf("info = %+v", info)
	}
	// The wire names are lowercase, as the reader reads them.
	if len(info.TOC) > 0 && !strings.Contains(string(body), `"toc":[{"title":`) {
		t.Errorf("toc JSON = %s", body)
	}

	path := info.Spine[info.Start].Path
	resp, body = f.do(t, "GET", fmt.Sprintf("/v1/books/%d/read/%s", b.ID, path), "", "")
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Text.") {
		t.Fatalf("chapter %s: %d %s", path, resp.StatusCode, body)
	}
	// A chapter opened by its URL must not run as shelf.
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.HasPrefix(csp, "sandbox;") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("chapter CSP = %q", csp)
	}
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "text/html") {
		t.Errorf("chapter served as %q", ct)
	}

	for _, bad := range []string{"../index.db", "META-INF/container.xml", "nope.xhtml"} {
		if resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/read/%s", b.ID, bad), "", ""); resp.StatusCode != 404 {
			t.Errorf("%s: %d, want 404", bad, resp.StatusCode)
		}
	}
}

func TestServedTypeNeverHTML(t *testing.T) {
	for _, typ := range []string{"", "text/html", "Text/HTML", " TEXT/html; charset=utf-8"} {
		if got := servedType(typ); got != "application/octet-stream" {
			t.Errorf("servedType(%q) = %q", typ, got)
		}
	}
	if got := servedType("image/jpeg"); got != "image/jpeg" {
		t.Errorf("servedType(image/jpeg) = %q", got)
	}
}

func TestReadRefusesAFormatItCannotShow(t *testing.T) {
	f, _, _ := readerFixture(t)
	books, _ := f.db.All()
	for _, b := range books {
		if b.Format == library.FormatTXT {
			// A text file is read by the browser from /file; it has no
			// files inside it.
			if resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/read/x", b.ID), "", ""); resp.StatusCode != 400 {
				t.Errorf("resource of a TXT: %d, want 400", resp.StatusCode)
			}
			if resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/pages/0", b.ID), "", ""); resp.StatusCode != 400 {
				t.Errorf("page of a TXT: %d, want 400", resp.StatusCode)
			}
		}
	}
}

func TestSearchInsideABook(t *testing.T) {
	f, _, b := readerFixture(t)
	resp, body := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/search?q=text", b.ID), "", "")
	if resp.StatusCode != 200 {
		t.Fatalf("search: %d %s", resp.StatusCode, body)
	}
	var res struct{ Hits []SearchHit }
	json.Unmarshal(body, &res)
	if len(res.Hits) == 0 || !strings.HasPrefix(res.Hits[0].Pointer, "/body/DocFragment[") || res.Hits[0].Length != 4 {
		t.Fatalf("hits = %+v", res.Hits)
	}
	if resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/search?q=", b.ID), "", ""); resp.StatusCode != 400 {
		t.Errorf("empty query: %d, want 400", resp.StatusCode)
	}
}

// The web reader's place is written where the e-reader's sync reads it, and
// the newest position from any device is the one the reader opens at.
func TestPositionSyncsThroughTheProgressStore(t *testing.T) {
	f, store, b := readerFixture(t)
	url := fmt.Sprintf("/v1/books/%d/position", b.ID)
	if resp, body := f.do(t, "GET", url, "", ""); resp.StatusCode != 200 || !strings.Contains(string(body), `"position":null`) {
		t.Fatalf("no position yet: %d %s", resp.StatusCode, body)
	}
	ptr := "/body/DocFragment[2]/body/p[1]/text().3"
	resp, body := f.do(t, "PUT", url, "application/json", `{"progress":"`+ptr+`","percentage":0.4}`)
	if resp.StatusCode != 200 {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	got, err := store.GetProgress("reader", b.DocID)
	if err != nil || got.Progress != ptr || got.Device != webDevice {
		t.Fatalf("stored = %+v, %v; want the web's position under the book's document id", got, err)
	}

	// The e-reader pushes a newer one.
	store.PutProgress("reader", kosync.Progress{Document: b.DocID, Progress: "/body/DocFragment[3]", Percentage: 0.6, Device: "x4pro", DeviceID: "dev"})
	_, body = f.do(t, "GET", url, "", "")
	var res PositionResult
	json.Unmarshal(body, &res)
	if res.Position == nil || res.Position.Device != "x4pro" || res.Position.Percentage != 0.6 {
		t.Errorf("position = %+v, want the reader's newer one", res.Position)
	}

	for _, bad := range []string{`{"progress":"","percentage":0.1}`, `{"progress":"x","percentage":2}`, `{"progress":"` + strings.Repeat("x", 2000) + `","percentage":0.1}`} {
		if resp, _ := f.do(t, "PUT", url, "application/json", bad); resp.StatusCode != 400 {
			t.Errorf("%.40s: %d, want 400", bad, resp.StatusCode)
		}
	}
}

func TestHighlightsRoundTrip(t *testing.T) {
	f, store, b := readerFixture(t)
	url := fmt.Sprintf("/v1/books/%d/highlights", b.ID)
	resp, body := f.do(t, "POST", url, "application/json",
		`{"start":"/body/DocFragment[2]/body/p[1]/text().0","end":"/body/DocFragment[2]/body/p[1]/text().4","text":"Text","color":"green","percentage":0.5}`)
	if resp.StatusCode != 201 {
		t.Fatalf("add: %d %s", resp.StatusCode, body)
	}
	var h kosync.Highlight
	json.Unmarshal(body, &h)

	resp, body = f.do(t, "PATCH", fmt.Sprintf("/v1/highlights/%d", h.ID), "application/json", `{"note":"why","color":"green"}`)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"note":"why"`) {
		t.Fatalf("patch: %d %s", resp.StatusCode, body)
	}
	_, body = f.do(t, "GET", url, "", "")
	if !strings.Contains(string(body), `"text":"Text"`) {
		t.Errorf("list = %s", body)
	}
	// Another account's highlight is not found, not editable.
	store.CreateUser("other", kosync.PasswordKey("pw"))
	if resp, _ := f.do(t, "DELETE", fmt.Sprintf("/v1/highlights/%d?user=other", h.ID), "", ""); resp.StatusCode != 404 {
		t.Errorf("delete as another account: %d, want 404", resp.StatusCode)
	}
	if resp, _ := f.do(t, "DELETE", fmt.Sprintf("/v1/highlights/%d", h.ID), "", ""); resp.StatusCode != 204 {
		t.Errorf("delete: %d, want 204", resp.StatusCode)
	}
	if resp, _ := f.do(t, "POST", url, "application/json", `{"start":"a","end":"b","text":"x","color":"javascript:"}`); resp.StatusCode != 400 {
		t.Errorf("bad color: %d, want 400", resp.StatusCode)
	}
}

// A metadata edit rewrites the file; its highlights follow it to the new hash.
func TestEditKeepsHighlights(t *testing.T) {
	f, _, b := readerFixture(t)
	url := fmt.Sprintf("/v1/books/%d/highlights", b.ID)
	f.do(t, "POST", url, "application/json", `{"start":"/body/p[1]","end":"/body/p[1]/text().4","text":"Text"}`)
	if resp, body := f.do(t, "PATCH", fmt.Sprintf("/v1/books/%d", b.ID), "application/json", `{"title":"Renamed"}`); resp.StatusCode != 200 {
		t.Fatalf("patch: %d %s", resp.StatusCode, body)
	}
	_, body := f.do(t, "GET", url, "", "")
	if !strings.Contains(string(body), `"text":"Text"`) {
		t.Errorf("after an edit: %s; the highlight was lost", body)
	}
}

func TestDefine(t *testing.T) {
	f, _, _ := readerFixture(t)
	if resp, _ := f.do(t, "GET", "/v1/define?word=box", "", ""); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("no dictionary: %d, want 503", resp.StatusCode)
	}
	f.svc.DictDir = filepath.Join("..", "dict", "testdata", "wordnet")
	resp, body := f.do(t, "GET", "/v1/define?word=boxes", "", "")
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"entries":[{`) || !strings.Contains(string(body), `"attribution"`) {
		t.Fatalf("define: %d %s", resp.StatusCode, body)
	}
	resp, body = f.do(t, "GET", "/v1/define?word=zzzzq", "", "")
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"entries":[]`) {
		t.Errorf("unknown word: %d %s", resp.StatusCode, body)
	}
}

func TestReaderMCPTools(t *testing.T) {
	f, _, b := readerFixture(t)
	r := callTool(t, f.fixture, "search_in_book", fmt.Sprintf(`{"id":%d,"query":"text"}`, b.ID))
	hits, _ := r["structuredContent"].(map[string]any)["hits"].([]any)
	if r["isError"] != false || len(hits) == 0 {
		t.Errorf("search_in_book: %v", r)
	}
	f.svc.DictDir = filepath.Join("..", "dict", "testdata", "wordnet")
	r = callTool(t, f.fixture, "define_word", `{"word":"boxes"}`)
	if r["isError"] != false || !strings.Contains(fmt.Sprint(r["structuredContent"]), "box") {
		t.Errorf("define_word: %v", r)
	}
	r = callTool(t, f.fixture, "list_highlights", fmt.Sprintf(`{"id":%d}`, b.ID))
	if r["isError"] != false {
		t.Errorf("list_highlights: %v", r)
	}
}
