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

func withDeliveries(t *testing.T, f *realFixture, accounts ...string) *kosync.Store {
	t.Helper()
	store, err := kosync.OpenStore(filepath.Join(t.TempDir(), "progress.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, a := range accounts {
		if err := store.CreateUser(a, kosync.PasswordKey("pw-"+a)); err != nil {
			t.Fatal(err)
		}
	}
	f.svc.AccountDB = store
	f.svc.Deliveries = store
	return store
}

func TestDeliverQueuesABookOnce(t *testing.T) {
	f := newRealFixture(t)
	withDeliveries(t, f, "x4")
	b := f.book(t, "A Wizard of Earthsea")

	body := fmt.Sprintf(`{"book_id":%d}`, b.ID)
	resp, raw := f.do(t, "POST", "/v1/deliveries", "application/json", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("deliver: %d %s", resp.StatusCode, raw)
	}
	var res DeliveryResult
	json.Unmarshal(raw, &res)
	d := res.Delivery
	if !res.Queued || d.Account != "x4" || d.BookID != b.ID || d.Status != DeliveryPending ||
		d.Href != fmt.Sprintf("/opds/deliveries/%d.epub", d.ID) {
		t.Errorf("result = %+v", res)
	}

	// Again while it is waiting: the same delivery, nothing new.
	resp, raw = f.do(t, "POST", "/v1/deliveries", "application/json", body)
	var again DeliveryResult
	json.Unmarshal(raw, &again)
	if resp.StatusCode != http.StatusOK || again.Queued || again.Delivery.ID != d.ID {
		t.Errorf("second deliver: %d %s", resp.StatusCode, raw)
	}

	var list struct{ Deliveries []Delivery }
	f.getJSON(t, "/v1/deliveries?account=x4", &list)
	if len(list.Deliveries) != 1 || list.Deliveries[0].ID != d.ID {
		t.Errorf("list = %+v", list.Deliveries)
	}

	if resp, _ := f.do(t, "DELETE", fmt.Sprintf("/v1/deliveries/%d", d.ID), "", ""); resp.StatusCode != http.StatusNoContent {
		t.Errorf("cancel: %d", resp.StatusCode)
	}
	if resp, _ := f.do(t, "DELETE", fmt.Sprintf("/v1/deliveries/%d", d.ID), "", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("second cancel: %d, want 404", resp.StatusCode)
	}
}

func TestDeliverRefusesWhatTheReaderCannotFetch(t *testing.T) {
	f := newRealFixture(t)
	withDeliveries(t, f, "x4", "kobo")
	epub := f.book(t, "A Wizard of Earthsea")
	txt, err := f.db.ByPath(filepath.Join(f.root, "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		body string
		code int
	}{
		// Two accounts and no [kosync] user: which reader is a question.
		"no account":      {fmt.Sprintf(`{"book_id":%d}`, epub.ID), 400},
		"unknown account": {fmt.Sprintf(`{"book_id":%d,"account":"nobody"}`, epub.ID), 404},
		"not an epub":     {fmt.Sprintf(`{"book_id":%d,"account":"x4"}`, txt.ID), 400},
		"no book":         {`{"book_id":99999,"account":"x4"}`, 404},
		"no book id":      {`{"account":"x4"}`, 400},
		"unknown field":   {`{"book_id":1,"device":"x4"}`, 400},
	} {
		if resp, b := f.do(t, "POST", "/v1/deliveries", "application/json", tc.body); resp.StatusCode != tc.code {
			t.Errorf("%s: %d %s, want %d", name, resp.StatusCode, b, tc.code)
		}
	}
	if resp, _ := f.do(t, "GET", "/v1/deliveries?status=lost", "", ""); resp.StatusCode != 400 {
		t.Errorf("bad status filter: %d, want 400", resp.StatusCode)
	}
}

func TestDeliverDefaultsToTheOnlyAccount(t *testing.T) {
	f := newRealFixture(t)
	withDeliveries(t, f, "x4")
	b := f.book(t, "A Wizard of Earthsea")
	res, err := f.svc.Deliver("", b.ID)
	if err != nil || res.Delivery.Account != "x4" {
		t.Fatalf("deliver = %+v, %v", res, err)
	}
	f.svc.DefaultUser = "configured"
	if _, err := f.svc.Deliver("", b.ID); err == nil || !strings.Contains(err.Error(), `"configured"`) {
		t.Errorf("with [kosync] user set, the default is that user: err = %v", err)
	}
}

func TestDeliveryStatusFilters(t *testing.T) {
	f := newRealFixture(t)
	store := withDeliveries(t, f, "x4")
	b := f.book(t, "A Wizard of Earthsea")
	res, err := f.svc.Deliver("x4", b.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := res.Delivery.ID

	count := func(status string) int {
		got, err := f.svc.ListDeliveries("", status)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if count(DeliveryPending) != 1 || count(DeliverySent) != 0 || count(DeliveryDelivered) != 0 {
		t.Error("a new delivery should be pending only")
	}
	store.MarkDeliverySent("x4", id)
	if count(DeliveryPending) != 1 || count(DeliverySent) != 1 {
		t.Error("a sent delivery is still pending, and is sent")
	}
	store.AckDelivery("x4", id)
	if count(DeliveryPending) != 0 || count(DeliveryDelivered) != 1 || count("") != 1 {
		t.Error("an acknowledged delivery is delivered and no longer pending")
	}
}

// An edit changes a book's hash; the queued delivery must follow it, or the
// reader is offered a book the catalog no longer serves.
func TestEditKeepsADeliveryQueued(t *testing.T) {
	f := newRealFixture(t)
	store := withDeliveries(t, f, "x4")
	b := f.book(t, "A Wizard of Earthsea")
	if _, err := f.svc.Deliver("x4", b.ID); err != nil {
		t.Fatal(err)
	}
	if resp, raw := f.do(t, "PATCH", fmt.Sprintf("/v1/books/%d", b.ID), "application/json", `{"title":"Earthsea"}`); resp.StatusCode != 200 {
		t.Fatalf("patch: %d %s", resp.StatusCode, raw)
	}
	edited, err := f.db.ByPath(b.Path)
	if err != nil {
		t.Fatal(err)
	}
	if edited.SHA256 == b.SHA256 {
		t.Fatal("the edit did not change the hash; the test proves nothing")
	}
	pending, _ := store.Deliveries("x4", true)
	if len(pending) != 1 || pending[0].SHA256 != edited.SHA256 {
		t.Errorf("pending = %+v, want one at the new hash %s", pending, edited.SHA256)
	}
}

func TestDeliveriesUnavailableWithoutAStore(t *testing.T) {
	f := newRealFixture(t)
	if resp, _ := f.do(t, "GET", "/v1/deliveries", "", ""); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("got %d, want 503", resp.StatusCode)
	}
	var me Me
	f.getJSON(t, "/v1/me", &me)
	if me.Features.Deliveries {
		t.Error("me reports deliveries with no store")
	}
	withDeliveries(t, f)
	f.getJSON(t, "/v1/me", &me)
	if !me.Features.Deliveries {
		t.Error("me does not report deliveries")
	}
}

func TestDeliveryMCPTools(t *testing.T) {
	f := newRealFixture(t)
	withDeliveries(t, f, "x4")
	b := f.book(t, "A Wizard of Earthsea")

	r := callTool(t, f.fixture, "deliver_to_reader", fmt.Sprintf(`{"book_id":%d}`, b.ID))
	if r["isError"] != false {
		t.Fatalf("deliver_to_reader: %v", r)
	}
	r = callTool(t, f.fixture, "list_deliveries", `{"status":"pending"}`)
	list := r["structuredContent"].(map[string]any)["deliveries"].([]any)
	if len(list) != 1 {
		t.Fatalf("list_deliveries: %v", r)
	}
	id := list[0].(map[string]any)["id"].(float64)
	r = callTool(t, f.fixture, "cancel_delivery", fmt.Sprintf(`{"id":%d}`, int64(id)))
	if r["isError"] != false {
		t.Errorf("cancel_delivery: %v", r)
	}
	// A format the reader cannot fetch is a tool error, not a silent queue.
	txt, _ := f.db.ByPath(filepath.Join(f.root, "notes.txt"))
	if txt == nil || txt.Format != library.FormatTXT {
		t.Fatal("fixture lost its TXT")
	}
	r = callTool(t, f.fixture, "deliver_to_reader", fmt.Sprintf(`{"book_id":%d}`, txt.ID))
	if r["isError"] != true {
		t.Errorf("TXT delivery: %v, want a tool error", r)
	}
}

func TestAutoDeliverQueuesAShelfOnce(t *testing.T) {
	f := newRealFixture(t)
	store := withDeliveries(t, f, "x4")
	epub := f.book(t, "A Wizard of Earthsea")
	txt, err := f.db.ByPath(filepath.Join(f.root, "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.CreateShelf(library.Shelf{Name: "Everything", Kind: library.KindManual, DeliverTo: "x4"}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.AddToShelf("Everything", []string{epub.Path, txt.Path}); err != nil {
		t.Fatal(err)
	}

	n, err := f.svc.AutoDeliver()
	if err != nil || n != 1 {
		t.Fatalf("first pass: %d queued, %v; want 1 (the EPUB only)", n, err)
	}
	all, _ := store.Deliveries("x4", false)
	if len(all) != 1 || all[0].SHA256 != epub.SHA256 || all[0].Source != "shelf:Everything" {
		t.Fatalf("deliveries = %+v", all)
	}

	// The reader confirms it, then deletes it. Every later pass leaves it be.
	if err := store.AckDelivery("x4", all[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.AutoDeliver(); err != nil || n != 0 {
		t.Errorf("second pass: %d queued, %v; want 0", n, err)
	}
	if d, _ := store.Delivery("x4", all[0].ID); d.Pending() {
		t.Error("a confirmed delivery was put back on the queue")
	}
}

func TestAutoDeliverSkipsWhatSyncPlaced(t *testing.T) {
	f := newRealFixture(t)
	store := withDeliveries(t, f, "x4")
	epub := f.book(t, "A Wizard of Earthsea")
	if err := f.db.CreateShelf(library.Shelf{Name: "Fantasy", Kind: library.KindQuery,
		Query: "author:guin", DeliverTo: "x4"}); err != nil {
		t.Fatal(err)
	}
	f.svc.SyncedTo = func(account string) map[string]bool {
		if account != "x4" {
			t.Errorf("asked about %q", account)
		}
		return map[string]bool{epub.Path: true}
	}
	if n, err := f.svc.AutoDeliver(); err != nil || n != 0 {
		t.Errorf("%d queued, %v; want 0: the reader already has it from a sync", n, err)
	}
	if all, _ := store.Deliveries("", false); len(all) != 0 {
		t.Errorf("deliveries = %+v", all)
	}

	// The same shelf, once sync has not placed it: queued.
	f.svc.SyncedTo = func(string) map[string]bool { return nil }
	if n, err := f.svc.AutoDeliver(); err != nil || n != 1 {
		t.Errorf("%d queued, %v; want 1", n, err)
	}
}

func TestAutoDeliverReportsAMissingAccount(t *testing.T) {
	f := newRealFixture(t)
	withDeliveries(t, f, "x4")
	epub := f.book(t, "A Wizard of Earthsea")
	for name, to := range map[string]string{"Gone": "kobo", "Fine": "x4"} {
		if err := f.db.CreateShelf(library.Shelf{Name: name, Kind: library.KindManual, DeliverTo: to}); err != nil {
			t.Fatal(err)
		}
		if err := f.db.AddToShelf(name, []string{epub.Path}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := f.svc.AutoDeliver()
	if n != 1 || err == nil || !strings.Contains(err.Error(), `"kobo"`) {
		t.Errorf("%d queued, err %v; want the good shelf delivered and the bad one named", n, err)
	}
}

func TestShelvesShowWhereTheyDeliver(t *testing.T) {
	f := newRealFixture(t)
	if err := f.db.SetShelfDeliverTo("to-read", "x4"); err != nil {
		t.Fatal(err)
	}
	var res struct{ Shelves []Shelf }
	f.getJSON(t, "/v1/shelves", &res)
	if len(res.Shelves) != 1 || res.Shelves[0].DeliverTo != "x4" {
		t.Errorf("shelves = %+v", res.Shelves)
	}
}
