package opds

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

type deliveryFixture struct {
	srv   *httptest.Server
	store *kosync.Store
	epub  *library.Book
	pdf   *library.Book
	body  []byte
}

// newDeliveryFixture serves a catalog that is open to anyone, as the
// strictest case: the deliveries paths must still ask who is calling.
func newDeliveryFixture(t *testing.T) *deliveryFixture {
	t.Helper()
	dir := t.TempDir()
	body := []byte("PK\x03\x04 the delivered book's bytes, long enough to count")
	epubPath := filepath.Join(dir, "delivered.epub")
	if err := os.WriteFile(epubPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	epub := &library.Book{
		SHA256: strings.Repeat("d", 64), Path: epubPath, Format: library.FormatEPUB,
		Title: "Morning Brief", Authors: []string{"shelf"}, Size: int64(len(body)),
		MTimeUnix: fixedTime.Unix(), AddedUnix: fixedTime.Unix(),
	}
	pdf := &library.Book{
		SHA256: strings.Repeat("f", 64), Path: filepath.Join(dir, "scan.pdf"), Format: library.FormatPDF,
		Title: "A PDF", Size: 10, MTimeUnix: fixedTime.Unix(), AddedUnix: fixedTime.Unix(),
	}
	c := newCatalog(t, epub, pdf)

	store, err := kosync.OpenStore(filepath.Join(dir, "progress.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, u := range []string{"x4", "other"} {
		if err := store.CreateUser(u, kosync.PasswordKey("pw-"+u)); err != nil {
			t.Fatal(err)
		}
	}

	s := NewServer(c, nil)
	s.Deliveries = store
	s.Accounts = store
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &deliveryFixture{srv: srv, store: store, epub: epub, pdf: pdf, body: body}
}

func (f *deliveryFixture) enqueue(t *testing.T, user string, b *library.Book) kosync.Delivery {
	t.Helper()
	d, _, err := f.store.EnqueueDelivery(user, b.SHA256, b.Title, "")
	if err != nil {
		t.Fatal(err)
	}
	return *d
}

func (f *deliveryFixture) do(t *testing.T, method, path, user string, header http.Header) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, f.srv.URL+path, nil)
	if user != "" {
		req.SetBasicAuth(user, "pw-"+user)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestDeliveriesNeedAnAccountEvenWhenTheCatalogIsOpen(t *testing.T) {
	f := newDeliveryFixture(t)
	d := f.enqueue(t, "x4", f.epub)
	for _, tc := range []struct{ method, path string }{
		{"GET", deliveriesPath},
		{"GET", DeliveryHref(d.ID)},
		{"POST", fmt.Sprintf("%s/%d/ack", deliveriesPath, d.ID)},
	} {
		resp, _ := f.do(t, tc.method, tc.path, "", nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without credentials: %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}
	// The open catalog itself is unaffected.
	if resp, _ := f.do(t, "GET", rootPath, "", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("open catalog root: %d, want 200", resp.StatusCode)
	}
}

func TestDeliveriesAreOffWithoutAStore(t *testing.T) {
	c := newCatalog(t, book(1))
	srv := newServer(t, c, staticAuth{"reader": "pw"})
	req, _ := http.NewRequest("GET", srv.URL+deliveriesPath, nil)
	req.SetBasicAuth("reader", "pw")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("got %d, want 404", resp.StatusCode)
	}
}

// What the reader will do with the feed, through the port of its parser: see
// the books, download from the delivery link, and find the id to ack with.
func TestFirmwareSeesOnlyItsOwnDownloadableDeliveries(t *testing.T) {
	f := newDeliveryFixture(t)
	mine := f.enqueue(t, "x4", f.epub)
	f.enqueue(t, "x4", f.pdf)     // not downloadable by the firmware: left out
	f.enqueue(t, "other", f.epub) // someone else's
	gone, _, _ := f.store.EnqueueDelivery("x4", strings.Repeat("0", 64), "Deleted Book", "")

	resp, body := f.do(t, "GET", deliveriesPath, "x4", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("feed: %d %s", resp.StatusCode, body)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	parsed, err := fwParse(body)
	if err != nil {
		t.Fatal(err)
	}
	got := parsed.books()
	if len(got) != 1 {
		t.Fatalf("firmware sees %d books, want 1: %+v", len(got), got)
	}
	if got[0].Href != DeliveryHref(mine.ID) {
		t.Errorf("href = %q, want %q", got[0].Href, DeliveryHref(mine.ID))
	}
	if want := fmt.Sprintf("urn:shelf:delivery:%d", mine.ID); got[0].ID != want {
		t.Errorf("id = %q, want %q", got[0].ID, want)
	}
	if got[0].Title != "Morning Brief" {
		t.Errorf("title = %q", got[0].Title)
	}

	// Left out of the feed is not dropped from the queue.
	if d, _ := f.store.Delivery("x4", gone.ID); d == nil || !d.Pending() {
		t.Errorf("a delivery whose book left the index must stay queued, got %+v", d)
	}
}

// A morning brief is marked so the reader can file it apart; other
// deliveries are not.
func TestFirmwareSeesWhichDeliveryIsABrief(t *testing.T) {
	f := newDeliveryFixture(t)
	brief, _, err := f.store.EnqueueDelivery("x4", f.epub.SHA256, f.epub.Title, kosync.DeliverySourceBrief)
	if err != nil {
		t.Fatal(err)
	}
	_, body := f.do(t, "GET", deliveriesPath, "x4", nil)
	parsed, err := fwParse(body)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.books(); len(got) != 1 || !got[0].Brief {
		t.Fatalf("firmware should see one brief, got %+v", got)
	}

	if err := f.store.CancelDelivery(brief.ID); err != nil {
		t.Fatal(err)
	}
	f.enqueue(t, "x4", f.epub)
	_, body = f.do(t, "GET", deliveriesPath, "x4", nil)
	parsed, err = fwParse(body)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.books(); len(got) != 1 || got[0].Brief {
		t.Fatalf("a manual delivery must not be marked a brief, got %+v", got)
	}
}

func TestDeliveryStaysQueuedUntilAcknowledged(t *testing.T) {
	f := newDeliveryFixture(t)
	d := f.enqueue(t, "x4", f.epub)

	// A partial (Range) download is not a send.
	resp, _ := f.do(t, "GET", DeliveryHref(d.ID), "x4", http.Header{"Range": {"bytes=0-3"}})
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("range: %d, want 206", resp.StatusCode)
	}
	if got, _ := f.store.Delivery("x4", d.ID); got.SentAt != 0 || got.Attempts != 1 {
		t.Errorf("after range: %+v, want 1 attempt and not sent", got)
	}

	resp, body := f.do(t, "GET", DeliveryHref(d.ID), "x4", nil)
	if resp.StatusCode != http.StatusOK || string(body) != string(f.body) {
		t.Fatalf("download: %d %q", resp.StatusCode, body)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "shelf%20-%20Morning%20Brief.epub") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	got, _ := f.store.Delivery("x4", d.ID)
	if got.SentAt == 0 || got.Attempts != 2 || !got.Pending() {
		t.Fatalf("after full download: %+v, want sent, 2 attempts, still pending", got)
	}
	if _, feed := f.do(t, "GET", deliveriesPath, "x4", nil); !strings.Contains(string(feed), DeliveryHref(d.ID)) {
		t.Error("a sent but unacknowledged delivery left the feed")
	}

	ack := fmt.Sprintf("%s/%d/ack", deliveriesPath, d.ID)
	if resp, _ := f.do(t, "POST", ack, "x4", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("ack: %d, want 204", resp.StatusCode)
	}
	if resp, _ := f.do(t, "POST", ack, "x4", nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("repeated ack: %d, want 204", resp.StatusCode)
	}
	if _, feed := f.do(t, "GET", deliveriesPath, "x4", nil); strings.Contains(string(feed), DeliveryHref(d.ID)) {
		t.Error("an acknowledged delivery is still in the feed")
	}
}

func TestAnotherAccountsDeliveryIsNotFound(t *testing.T) {
	f := newDeliveryFixture(t)
	d := f.enqueue(t, "x4", f.epub)
	for _, tc := range []struct{ method, path string }{
		{"GET", DeliveryHref(d.ID)},
		{"POST", fmt.Sprintf("%s/%d/ack", deliveriesPath, d.ID)},
		{"GET", deliveriesPath + "/999.epub"},
		{"POST", deliveriesPath + "/nope/ack"},
	} {
		if resp, _ := f.do(t, tc.method, tc.path, "other", nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s as another account: %d, want 404", tc.method, tc.path, resp.StatusCode)
		}
	}
	if got, _ := f.store.Delivery("x4", d.ID); !got.Pending() || got.Attempts != 0 {
		t.Errorf("another account changed the delivery: %+v", got)
	}
}
