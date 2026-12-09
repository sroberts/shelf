package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/shelf/internal/config"
	"github.com/sroberts/shelf/internal/epub"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
	syncpkg "github.com/sroberts/shelf/internal/sync"
	"github.com/sroberts/shelf/internal/syncrun"
)

// realFixture is a library of real EPUBs, scanned the way `shelf scan` does,
// with uploads, metadata edits and a mounted card to sync to. The other
// fixture's books are placeholder bytes, which is enough for reading but not
// for anything that opens the file.
type realFixture struct {
	*fixture
	card string
	cfg  *config.Config
}

func writeEPUB(t *testing.T, path, title, author string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := epub.WriteSimple(f, epub.SimpleBook{
		Title: title, Authors: []string{author}, Date: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC),
		Description: "<p>A <b>fine</b> book.</p>", Paragraphs: []string{"Text."},
	}); err != nil {
		t.Fatal(err)
	}
}

func epubBytes(t *testing.T, title, author string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.epub")
	writeEPUB(t, path, title, author)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newRealFixture(t *testing.T) *realFixture {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "library")
	writeEPUB(t, filepath.Join(root, "Le Guin", "Earthsea.epub"), "A Wizard of Earthsea", "Ursula K. Le Guin")
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("plain text"), 0o644)

	db, err := library.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Scan(context.Background(), root, library.ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateShelf(library.Shelf{Name: "to-read", Kind: library.KindManual}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Paths = config.StoragePaths(filepath.Join(dir, "storage"))
	cfg.LibraryRoot = root
	cfg.NamingTemplate = "{author}/{title}"
	cfg.Sync.InterOpDelay = config.Duration{}
	card := filepath.Join(dir, "card")
	os.MkdirAll(card, 0o755)
	cfg.Devices = []config.Device{{Nickname: "card", Root: "/Books", Transport: config.TransportSD, Mount: card}}
	if err := cfg.Paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(cfg.Paths.ConfigFile(), []byte("library_root = "+fmt.Sprintf("%q", root)+"\n"), 0o600)

	ctx, cancel := context.WithCancel(context.Background())
	syncSvc := NewSyncService(ctx, &cfg, cfg.Paths.ConfigFile())
	t.Cleanup(func() { cancel(); syncSvc.Wait() })

	shelves := filepath.Join(dir, "shelves.toml")
	svc := &Service{
		DB: db, LibraryRoot: root, Version: "test",
		Progress:       fakeProgress{"reader": {}},
		Genres:         fakeGenres{},
		SaveShelves:    func() error { return db.SaveShelves(shelves) },
		ReloadShelves:  func() error { return db.LoadShelves(shelves) },
		ImportTemplate: cfg.NamingTemplate,
		StageDir:       filepath.Join(dir, "stage"),
		Sync:           syncSvc,
	}
	auth := func(r *http.Request) (Caller, bool) {
		u, p, ok := r.BasicAuth()
		// X-Test-Outpost stands in for a verified gateway identity.
		return Caller{User: u, Outpost: r.Header.Get("X-Test-Outpost") != ""}, ok && u == "reader" && p == "pw"
	}
	mux := http.NewServeMux()
	srv := NewServer(svc, auth, nil)
	srv.Info = Info{Auth: "basic", Features: Features{OPDS: true}}
	srv.Mount(mux)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	return &realFixture{fixture: &fixture{svc: svc, db: db, root: root, srv: hs, shelfs: shelves}, card: card, cfg: &cfg}
}

func (f *realFixture) book(t *testing.T, title string) *library.Book {
	t.Helper()
	books, err := f.db.Search(fmt.Sprintf("title:%q", title), library.SearchOptions{})
	if err != nil || len(books) != 1 {
		t.Fatalf("find %q: %d books, %v", title, len(books), err)
	}
	return books[0]
}

func TestMeDescribesTheServer(t *testing.T) {
	f := newRealFixture(t)
	var me Me
	f.getJSON(t, "/v1/me", &me)
	if me.User != "reader" || me.Auth != "basic" || me.ProgressUser != "reader" {
		t.Errorf("me = %+v", me)
	}
	want := Features{AI: true, OPDS: true, Sync: true, Upload: true, Progress: true}
	if me.Features != want {
		t.Errorf("features = %+v, want %+v", me.Features, want)
	}
}

func TestPatchBookRewritesTheFileInPlace(t *testing.T) {
	f := newRealFixture(t)
	before := f.book(t, "A Wizard of Earthsea")
	f.svc.Genres.(fakeGenres)[before.SHA256] = "fantasy"

	resp, body := f.do(t, "PATCH", fmt.Sprintf("/v1/books/%d", before.ID), "application/json",
		`{"title":"The Wizard of Earthsea","authors":["Ursula Le Guin"," "],"series":"Earthsea","series_index":1,"tags":["fantasy","classic"]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("patch: %d %s", resp.StatusCode, body)
	}
	var got Book
	json.Unmarshal(body, &got)
	if got.Title != "The Wizard of Earthsea" || got.Series != "Earthsea" || len(got.Authors) != 1 || len(got.Tags) != 2 {
		t.Errorf("patched book = %+v", got)
	}
	// The file did not move: its path is where the reader has it.
	if got.Path != "Le Guin/Earthsea.epub" {
		t.Errorf("path = %q; a metadata edit must not move the file", got.Path)
	}
	// What changed is in the file, not only the index.
	ef, err := epub.Open(before.Path)
	if err != nil {
		t.Fatal(err)
	}
	if title := ef.Metadata().Title; title != "The Wizard of Earthsea" {
		t.Errorf("file title = %q", title)
	}
	ef.Close()
	// The genre followed the book to its new hash rather than being paid for again.
	if got.SHA256 == before.SHA256 || got.Genre != "fantasy" {
		t.Errorf("sha changed %v, genre %q", got.SHA256 != before.SHA256, got.Genre)
	}
	if got.Description != "A fine book." {
		t.Errorf("description = %q, want markup removed", got.Description)
	}

	txt := f.book(t, "notes")
	for name, tc := range map[string]struct{ path, body string }{
		"non-epub":      {fmt.Sprintf("/v1/books/%d", txt.ID), `{"title":"x"}`},
		"empty patch":   {fmt.Sprintf("/v1/books/%d", got.ID), `{}`},
		"unknown field": {fmt.Sprintf("/v1/books/%d", got.ID), `{"colour":"red"}`},
		"blank title":   {fmt.Sprintf("/v1/books/%d", got.ID), `{"title":"  "}`},
	} {
		if resp, body := f.do(t, "PATCH", tc.path, "application/json", tc.body); resp.StatusCode != 400 {
			t.Errorf("%s: %d %s, want 400", name, resp.StatusCode, body)
		}
	}
}

func upload(t *testing.T, f *realFixture, files map[string][]byte) (*http.Response, ImportResult) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("note", "ignored")
	for name, data := range files {
		w, _ := mw.CreateFormFile("file", name)
		w.Write(data)
	}
	mw.Close()
	resp, body := f.do(t, "POST", "/v1/books", mw.FormDataContentType(), buf.String())
	var out ImportResult
	json.Unmarshal(body, &out)
	return resp, out
}

func TestUploadPlacesFilesByTheTemplate(t *testing.T) {
	f := newRealFixture(t)
	existing, _ := os.ReadFile(f.book(t, "A Wizard of Earthsea").Path)

	resp, res := upload(t, f, map[string][]byte{
		"../../dune.epub": epubBytes(t, "Dune", "Frank Herbert"),
		"copy.epub":       existing,
		"virus.exe":       []byte("MZ"),
	})
	if resp.StatusCode != 200 {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	if len(res.Imported) != 1 || res.Imported[0].Title != "Dune" {
		t.Fatalf("imported = %+v", res.Imported)
	}
	// The client's "../.." is dropped; the template decides where it goes.
	if res.Imported[0].Path != "Frank Herbert/Dune.epub" {
		t.Errorf("placed at %q", res.Imported[0].Path)
	}
	if _, err := os.Stat(filepath.Join(f.root, "Frank Herbert", "Dune.epub")); err != nil {
		t.Errorf("not on disk: %v", err)
	}
	if len(res.Failed) != 2 {
		t.Fatalf("failed = %+v, want the duplicate and the .exe", res.Failed)
	}
	for _, fl := range res.Failed {
		if fl.Name == "copy.epub" && !strings.Contains(fl.Error, "already in the library") {
			t.Errorf("duplicate refused with %q", fl.Error)
		}
	}
	// Nothing is left in staging.
	if entries, _ := os.ReadDir(f.svc.StageDir); len(entries) != 0 {
		t.Errorf("staging left behind: %v", entries)
	}

	old := maxUpload
	maxUpload = 1 << 10
	t.Cleanup(func() { maxUpload = old })
	if resp, _ := upload(t, f, map[string][]byte{"big.epub": bytes.Repeat([]byte("x"), 4<<10)}); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized upload: %d, want 413", resp.StatusCode)
	}
	if resp, _ := f.do(t, "POST", "/v1/books", "application/json", `{}`); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("JSON upload: %d, want 415", resp.StatusCode)
	}
}

func TestShelfCreateAndDelete(t *testing.T) {
	f := newRealFixture(t)
	resp, body := f.do(t, "POST", "/v1/shelves", "application/json", `{"name":"fantasy","query":"author:\"le guin\""}`)
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	var sh Shelf
	json.Unmarshal(body, &sh)
	if sh.Kind != "query" || sh.Books != 1 {
		t.Errorf("shelf = %+v", sh)
	}
	if data, _ := os.ReadFile(f.shelfs); !strings.Contains(string(data), "fantasy") {
		t.Errorf("shelves.toml does not have the new shelf:\n%s", data)
	}

	for name, tc := range map[string]struct {
		body string
		code int
	}{
		"taken":     {`{"name":"to-read"}`, 409},
		"bad query": {`{"name":"x","query":"(tag:a"}`, 400},
		"slash":     {`{"name":"a/b"}`, 400},
		"no name":   {`{"query":"tag:x"}`, 400},
	} {
		if resp, body := f.do(t, "POST", "/v1/shelves", "application/json", tc.body); resp.StatusCode != tc.code {
			t.Errorf("%s: %d %s, want %d", name, resp.StatusCode, body, tc.code)
		}
	}

	if resp, _ := f.do(t, "DELETE", "/v1/shelves/fantasy", "", ""); resp.StatusCode != 204 {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	if data, _ := os.ReadFile(f.shelfs); strings.Contains(string(data), "fantasy") {
		t.Errorf("shelves.toml still has the deleted shelf:\n%s", data)
	}
	if resp, _ := f.do(t, "DELETE", "/v1/shelves/fantasy", "", ""); resp.StatusCode != 404 {
		t.Errorf("second delete: %d, want 404", resp.StatusCode)
	}
}

// The reader reports progress under the partial-MD5 of the file it holds. A
// converted or optimized book's bytes are not the library file's, so the
// position has to be joined back through the id the sync recorded in the
// manifest — or the book never shows as being read.
func TestProgressForAConvertedBookJoinsThroughTheManifest(t *testing.T) {
	f := newRealFixture(t)
	pdf, err := os.ReadFile(filepath.Join("..", "sync", "testdata", "text-layer.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(f.root, "paper.pdf")
	if err := os.WriteFile(src, pdf, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Scan(context.Background(), f.root, library.ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err := f.db.ByPath(src)
	if err != nil {
		t.Fatal(err)
	}

	// Listing before the sync loads the alias map, so this also proves the
	// job refreshes it rather than serving what was cached.
	var before ProgressList
	f.getJSON(t, "/v1/progress", &before)

	run := waitJob(t, f, startJob(t, f, `{}`).ID)
	if run.State != JobDone || run.Result == nil || run.Result.Failed != 0 {
		t.Fatalf("run = %+v result %+v", run, run.Result)
	}
	m, err := syncpkg.LoadManifest(f.cfg.Paths.DeviceStateFile("card"), "card", "/Books")
	if err != nil {
		t.Fatal(err)
	}
	e, ok := m.ByLocalPath()[src]
	if !ok {
		t.Fatalf("the PDF was not synced; manifest = %+v", m.Entries)
	}
	// Hashed from the card, not read from the manifest: this is the id the
	// reader will actually send.
	onCard, err := kosync.DocumentID(filepath.Join(f.card, filepath.FromSlash(e.DevicePath)))
	if err != nil {
		t.Fatal(err)
	}
	if onCard == b.DocID {
		t.Fatal("the converted copy has the library file's id; the test proves nothing")
	}

	// The reader pushes its position for the copy it holds.
	f.svc.Progress.(fakeProgress)["reader"][onCard] = kosync.Progress{
		Document: onCard, Percentage: 0.3, Device: "X4", Timestamp: 1700000900,
	}

	var p ProgressList
	f.getJSON(t, "/v1/progress", &p)
	if len(p.Books) != 1 || p.Books[0].Book.ID != b.ID || p.Books[0].Percentage != 30 {
		t.Fatalf("progress = %+v, want the converted book at 30%%", p.Books)
	}
	var got Book
	f.getJSON(t, fmt.Sprintf("/v1/books/%d", b.ID), &got)
	if got.Reading == nil || got.Reading.Percent != 30 {
		t.Errorf("book reading = %+v, want 30%%", got.Reading)
	}

	// Clearing the book clears the row the reader wrote, not only one under
	// the library's own id.
	if resp, body := f.do(t, "DELETE", fmt.Sprintf("/v1/progress/%d", b.ID), "", ""); resp.StatusCode != 204 {
		t.Fatalf("clear: %d %s", resp.StatusCode, body)
	}
	if _, left := f.svc.Progress.(fakeProgress)["reader"][onCard]; left {
		t.Error("the reader's position survived clearing the book")
	}
}

func TestClearProgress(t *testing.T) {
	f := newRealFixture(t)
	b := f.book(t, "A Wizard of Earthsea")
	f.svc.Progress.(fakeProgress)["reader"][b.DocID] = kosync.Progress{Document: b.DocID, Percentage: 0.5, Device: "X4", Timestamp: 1}

	var got Book
	f.getJSON(t, fmt.Sprintf("/v1/books/%d", b.ID), &got)
	if got.Reading == nil || got.Reading.Percent != 50 || got.Reading.Device != "X4" {
		t.Fatalf("reading = %+v", got.Reading)
	}

	path := fmt.Sprintf("/v1/progress/%d", b.ID)
	if resp, body := f.do(t, "DELETE", path, "", ""); resp.StatusCode != 204 {
		t.Fatalf("clear: %d %s", resp.StatusCode, body)
	}
	if resp, _ := f.do(t, "DELETE", path, "", ""); resp.StatusCode != 404 {
		t.Errorf("clear again: %d, want 404", resp.StatusCode)
	}
}

func TestCoverIsNotFoundWithoutOne(t *testing.T) {
	f := newRealFixture(t)
	b := f.book(t, "notes")
	if resp, _ := f.do(t, "GET", fmt.Sprintf("/v1/books/%d/cover", b.ID), "", ""); resp.StatusCode != 404 {
		t.Errorf("cover: %d, want 404", resp.StatusCode)
	}
}

func waitJob(t *testing.T, f *realFixture, id string) Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var j Job
		f.getJSON(t, "/v1/jobs/"+id, &j)
		if j.State != JobPlanning && j.State != JobRunning {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job still %s", j.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startJob(t *testing.T, f *realFixture, body string) Job {
	t.Helper()
	resp, b := f.do(t, "POST", "/v1/devices/card/sync", "application/json", body)
	if resp.StatusCode != 202 {
		t.Fatalf("start: %d %s", resp.StatusCode, b)
	}
	var j Job
	json.Unmarshal(b, &j)
	return j
}

func TestSyncJobPreviewsThenRuns(t *testing.T) {
	f := newRealFixture(t)

	var devs struct{ Devices []Device }
	f.getJSON(t, "/v1/devices", &devs)
	if len(devs.Devices) != 1 || devs.Devices[0].Name != "card" || !devs.Devices[0].Default || devs.Devices[0].LastSync != 0 {
		t.Fatalf("devices = %+v", devs.Devices)
	}

	preview := waitJob(t, f, startJob(t, f, `{"dry_run":true}`).ID)
	if preview.State != JobDone || preview.Plan == nil || preview.Plan.Uploads != 2 {
		t.Fatalf("preview = %+v plan %+v", preview, preview.Plan)
	}
	if entries, _ := os.ReadDir(f.card); len(entries) != 0 {
		t.Errorf("a preview wrote to the card: %v", entries)
	}

	run := waitJob(t, f, startJob(t, f, `{}`).ID)
	if run.State != JobDone || run.Result == nil || run.Result.Failed != 0 {
		t.Fatalf("run = %+v result %+v", run, run.Result)
	}
	if _, err := os.Stat(filepath.Join(f.card, "Books", "Ursula K. Le Guin", "A Wizard of Earthsea.epub")); err != nil {
		t.Errorf("book not on the card: %v", err)
	}

	f.getJSON(t, "/v1/devices", &devs)
	if devs.Devices[0].LastSync == 0 || devs.Devices[0].Books != 2 {
		t.Errorf("after sync: %+v", devs.Devices[0])
	}
	var jobs struct{ Jobs []Job }
	f.getJSON(t, "/v1/jobs", &jobs)
	if len(jobs.Jobs) != 2 || jobs.Jobs[0].ID != run.ID {
		t.Errorf("jobs = %d, newest %v", len(jobs.Jobs), jobs.Jobs)
	}

	for name, tc := range map[string]struct {
		path, body string
		code       int
	}{
		"unknown device": {"/v1/devices/nope/sync", `{}`, 404},
		"unknown shelf":  {"/v1/devices/card/sync", `{"shelf":"nope"}`, 404},
		"repath refused": {"/v1/devices/card/sync", `{"repath":true}`, 400},
	} {
		if resp, b := f.do(t, "POST", tc.path, "application/json", tc.body); resp.StatusCode != tc.code {
			t.Errorf("%s: %d %s, want %d", name, resp.StatusCode, b, tc.code)
		}
	}
}

// blockingSession holds Execute until released or cancelled, so a test can
// see a job while it runs.
type blockingSession struct{ release chan struct{} }

func (blockingSession) PlanOf() syncpkg.Plan {
	return syncpkg.Plan{Ops: []syncpkg.Op{{Kind: syncpkg.OpUpload}}}
}
func (blockingSession) NotesOf() []string { return nil }
func (b blockingSession) Execute(ctx context.Context, events func(syncpkg.Event)) (*syncpkg.Result, error) {
	events(syncpkg.Event{Kind: syncpkg.EventStart, Index: 1, Total: 1})
	select {
	case <-b.release:
		return &syncpkg.Result{Completed: 1}, nil
	case <-ctx.Done():
		return &syncpkg.Result{}, ctx.Err()
	}
}

func TestOneSyncPerDeviceAndCancel(t *testing.T) {
	f := newRealFixture(t)
	release := make(chan struct{})
	f.svc.Sync.Prepare = func(context.Context, *config.Config, config.Device, []*library.Book, syncrun.Options) (Session, error) {
		return blockingSession{release}, nil
	}

	first := startJob(t, f, `{}`)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var j Job
		f.getJSON(t, "/v1/jobs/"+first.ID, &j)
		if j.State == JobRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never ran: %+v", j)
		}
		time.Sleep(10 * time.Millisecond)
	}

	resp, body := f.do(t, "POST", "/v1/devices/card/sync", "application/json", `{}`)
	var busy map[string]string
	json.Unmarshal(body, &busy)
	if resp.StatusCode != 409 || busy["job"] != first.ID {
		t.Errorf("second sync: %d %s, want 409 naming %s", resp.StatusCode, body, first.ID)
	}

	if resp, _ := f.do(t, "DELETE", "/v1/jobs/"+first.ID, "", ""); resp.StatusCode != 202 {
		t.Errorf("cancel: %d", resp.StatusCode)
	}
	if j := waitJob(t, f, first.ID); j.State != JobCancelled || j.Error != "" {
		t.Errorf("after cancel: %s %q", j.State, j.Error)
	}
	// The device is free again.
	next := startJob(t, f, `{}`)
	close(release)
	if j := waitJob(t, f, next.ID); j.State != JobDone {
		t.Errorf("next job: %s %s", j.State, j.Error)
	}
}

func TestAddDeviceAppendsToTheConfig(t *testing.T) {
	f := newRealFixture(t)
	resp, body := f.do(t, "POST", "/v1/devices", "application/json", `{"name":"x4","host":"192.168.1.50"}`)
	if resp.StatusCode != 201 {
		t.Fatalf("add: %d %s", resp.StatusCode, body)
	}
	data, _ := os.ReadFile(f.cfg.Paths.ConfigFile())
	if !strings.Contains(string(data), `nickname = "x4"`) || !strings.Contains(string(data), "library_root") {
		t.Errorf("config.toml:\n%s", data)
	}
	if resp, _ := f.do(t, "POST", "/v1/devices", "application/json", `{"name":"x4","host":"10.0.0.1"}`); resp.StatusCode != 409 {
		t.Errorf("duplicate: %d, want 409", resp.StatusCode)
	}
	if resp, _ := f.do(t, "POST", "/v1/devices", "application/json", `{"name":"y"}`); resp.StatusCode != 400 {
		t.Errorf("no host: %d, want 400", resp.StatusCode)
	}
	// The name becomes a file name in the state directory, and the host is
	// pasted into a URL: neither may carry anything that changes where.
	for _, bad := range []string{
		`{"name":"../../escape","host":"10.0.0.2"}`,
		`{"name":"z","host":"10.0.0.2@evil.example"}`,
		`{"name":"z","host":"10.0.0.2?x"}`,
	} {
		if resp, body := f.do(t, "POST", "/v1/devices", "application/json", bad); resp.StatusCode != 400 {
			t.Errorf("%s: %d %s, want 400", bad, resp.StatusCode, body)
		}
	}
	if _, err := os.Stat(filepath.Join(f.cfg.Paths.State, "..", "escape.json")); err == nil {
		t.Error("a manifest was written outside the state directory")
	}
}

func TestMCPSyncDefaultsToAPreview(t *testing.T) {
	f := newRealFixture(t)
	r := callTool(t, f.fixture, "sync_to_device", `{}`)
	if r["isError"] != false {
		t.Fatalf("sync_to_device: %v", r)
	}
	id := r["structuredContent"].(map[string]any)["id"].(string)
	if j := waitJob(t, f, id); !j.DryRun || j.State != JobDone {
		t.Errorf("job = %+v; an agent's first call must only plan", j)
	}
	if entries, _ := os.ReadDir(f.card); len(entries) != 0 {
		t.Errorf("preview wrote to the card: %v", entries)
	}

	b := f.book(t, "A Wizard of Earthsea")
	r = callTool(t, f.fixture, "update_book_metadata", fmt.Sprintf(`{"id":%d,"tags":["mcp"]}`, b.ID))
	if r["isError"] != false || !strings.Contains(fmt.Sprint(r["structuredContent"]), "mcp") {
		t.Errorf("update_book_metadata: %v", r)
	}
	r = callTool(t, f.fixture, "create_shelf", `{"name":"to-read"}`)
	if r["isError"] != true || !strings.Contains(fmt.Sprint(r["content"]), "already exists") {
		t.Errorf("create_shelf on a taken name: %v", r)
	}
}

func TestDeleteBookRemovesTheFileAndItsShelfPlace(t *testing.T) {
	f := newRealFixture(t)
	b := f.book(t, "A Wizard of Earthsea")
	if err := f.db.AddToShelf("to-read", []string{b.Path}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SaveShelves(); err != nil {
		t.Fatal(err)
	}

	path := fmt.Sprintf("/v1/books/%d", b.ID)
	if resp, body := f.do(t, "DELETE", path, "", ""); resp.StatusCode != 200 {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(b.Path); !os.IsNotExist(err) {
		t.Errorf("file still on disk: %v", err)
	}
	// Its author folder is empty now, and goes with it; the root stays.
	if _, err := os.Stat(filepath.Join(f.root, "Le Guin")); !os.IsNotExist(err) {
		t.Errorf("empty author folder left behind: %v", err)
	}
	if _, err := os.Stat(f.root); err != nil {
		t.Errorf("library root: %v", err)
	}
	if data, _ := os.ReadFile(f.shelfs); strings.Contains(string(data), "Earthsea") {
		t.Errorf("shelves.toml still names the deleted book:\n%s", data)
	}
	if resp, _ := f.do(t, "GET", path, "", ""); resp.StatusCode != 404 {
		t.Errorf("get after delete: %d, want 404", resp.StatusCode)
	}
	if resp, _ := f.do(t, "DELETE", path, "", ""); resp.StatusCode != 404 {
		t.Errorf("second delete: %d, want 404", resp.StatusCode)
	}
}

// An agent's first call can only look, as with sync_to_device.
func TestMCPDeleteBookDefaultsToADryRun(t *testing.T) {
	f := newRealFixture(t)
	b := f.book(t, "A Wizard of Earthsea")

	r := callTool(t, f.fixture, "delete_book", fmt.Sprintf(`{"id":%d}`, b.ID))
	if r["isError"] != false || !strings.Contains(fmt.Sprint(r["structuredContent"]), "would_delete") {
		t.Fatalf("delete_book: %v", r)
	}
	if _, err := os.Stat(b.Path); err != nil {
		t.Fatalf("a dry run removed the file: %v", err)
	}

	r = callTool(t, f.fixture, "delete_book", fmt.Sprintf(`{"id":%d,"dry_run":false}`, b.ID))
	if r["isError"] != false || !strings.Contains(fmt.Sprint(r["structuredContent"]), "deleted") {
		t.Fatalf("delete_book dry_run false: %v", r)
	}
	if _, err := os.Stat(b.Path); !os.IsNotExist(err) {
		t.Errorf("file still on disk: %v", err)
	}
}

// A delete cannot be rolled back once the file is gone, so a shelves.toml that
// will not save is reported as a delete that happened, with a warning.
func TestDeleteBookSaysTheFileWentWhenShelvesWillNotSave(t *testing.T) {
	f := newRealFixture(t)
	b := f.book(t, "A Wizard of Earthsea")
	if err := f.db.AddToShelf("to-read", []string{b.Path}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SaveShelves(); err != nil {
		t.Fatal(err)
	}
	f.svc.SaveShelves = func() error { return errors.New("disk full") }

	res, err := f.svc.DeleteBook(b.ID, "reader")
	if err != nil || res == nil || !strings.HasPrefix(res.Warning, "deleted ") {
		t.Fatalf("DeleteBook = %+v, %v; want a delete that happened, with a warning", res, err)
	}
	if _, err := os.Stat(b.Path); !os.IsNotExist(err) {
		t.Errorf("file still on disk: %v", err)
	}
	// The rollback reloads shelves.toml, which still names the book; the
	// member is skipped because its row is gone.
	if books, _ := f.db.ShelfBooks("to-read"); len(books) != 0 {
		t.Errorf("shelf holds %d books after the rollback, want 0", len(books))
	}
}

// The warning reaches the client, so it must not carry the save's error text:
// a failed shelves.toml write is an os.PathError naming an absolute host path,
// which the 500 this used to be kept in the operator's log.
func TestDeleteBookWarningDoesNotLeakTheSaveError(t *testing.T) {
	f := newRealFixture(t)
	secret := filepath.Join(f.root, "..", "state", ".shelves.toml.123")
	f.svc.SaveShelves = func() error {
		return &os.PathError{Op: "write", Path: secret, Err: errors.New("no space left on device")}
	}

	a := f.book(t, "A Wizard of Earthsea")
	resp, body := f.do(t, "DELETE", fmt.Sprintf("/v1/books/%d", a.ID), "", "")
	if resp.StatusCode != 200 || !strings.Contains(string(body), "warning") {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), secret) || strings.Contains(string(body), "no space") {
		t.Errorf("REST warning leaks the save error: %s", body)
	}

	b := f.book(t, "notes")
	r := callTool(t, f.fixture, "delete_book", fmt.Sprintf(`{"id":%d,"dry_run":false}`, b.ID))
	if r["isError"] != false || !strings.Contains(fmt.Sprint(r["structuredContent"]), "warning") {
		t.Fatalf("delete_book: %v", r)
	}
	if out := fmt.Sprint(r); strings.Contains(out, secret) || strings.Contains(out, "no space") {
		t.Errorf("MCP result leaks the save error: %s", out)
	}
}

// The index keeps books a scan of some other directory found, and a delete
// removes whatever path the row holds. Neither REST nor MCP may reach a file
// outside the library root, and the refusal must not tell the caller where
// on the host that file is.
func TestDeleteBookRefusesAFileOutsideTheLibrary(t *testing.T) {
	f := newRealFixture(t)
	elsewhere := filepath.Join(filepath.Dir(f.root), "Downloads")
	outside := filepath.Join(elsewhere, "Tehanu.epub")
	writeEPUB(t, outside, "Tehanu", "Ursula K. Le Guin")
	if _, err := f.db.Scan(context.Background(), elsewhere, library.ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	b := f.book(t, "Tehanu")

	resp, body := f.do(t, "DELETE", fmt.Sprintf("/v1/books/%d", b.ID), "", "")
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("delete outside the root: %d %s, want 409", resp.StatusCode, body)
	}
	if strings.Contains(string(body), elsewhere) {
		t.Errorf("the refusal names a host path: %s", body)
	}
	r := callTool(t, f.fixture, "delete_book", fmt.Sprintf(`{"id":%d,"dry_run":false}`, b.ID))
	if r["isError"] != true {
		t.Errorf("delete_book outside the root: %v", r)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("a file outside the library was removed: %v", err)
	}
	if _, err := f.db.ByID(b.ID); err != nil {
		t.Errorf("its index row went: %v", err)
	}
}

// A missing or null dry_run plans; only an explicit false deletes, and an
// argument the tool does not know or cannot read is refused, not ignored.
func TestMCPDeleteBookOnlyDeletesOnAnExplicitFalse(t *testing.T) {
	f := newRealFixture(t)
	b := f.book(t, "A Wizard of Earthsea")
	for _, args := range []string{
		fmt.Sprintf(`{"id":%d,"dry_run":null}`, b.ID),
		fmt.Sprintf(`{"id":%d,"dry_run":"false"}`, b.ID),
		fmt.Sprintf(`{"id":%d,"dryRun":false}`, b.ID),
		fmt.Sprintf(`{"id":%d,"dry_run":0}`, b.ID),
		`{"dry_run":false}`,
	} {
		callTool(t, f.fixture, "delete_book", args)
		if _, err := os.Stat(b.Path); err != nil {
			t.Fatalf("%s removed the file: %v", args, err)
		}
	}
}

// The book page decides whether to offer Delete from in_library, so it must
// be false exactly where the delete would be refused.
func TestBookSaysWhetherItIsInTheLibrary(t *testing.T) {
	f := newRealFixture(t)
	elsewhere := filepath.Join(filepath.Dir(f.root), "Downloads")
	writeEPUB(t, filepath.Join(elsewhere, "Tehanu.epub"), "Tehanu", "Ursula K. Le Guin")
	if _, err := f.db.Scan(context.Background(), elsewhere, library.ScanOptions{}); err != nil {
		t.Fatal(err)
	}
	for title, want := range map[string]bool{"A Wizard of Earthsea": true, "Tehanu": false} {
		var got Book
		f.getJSON(t, fmt.Sprintf("/v1/books/%d", f.book(t, title).ID), &got)
		if got.InLibrary == nil || *got.InLibrary != want {
			t.Errorf("%s: in_library = %v, want %v", title, got.InLibrary, want)
		}
	}
	// Listings leave it out rather than resolve every book's path.
	resp, body := f.do(t, "GET", "/v1/books", "", "")
	if resp.StatusCode != 200 || strings.Contains(string(body), "in_library") {
		t.Errorf("listing: %d, has in_library: %v", resp.StatusCode, strings.Contains(string(body), "in_library"))
	}
}
