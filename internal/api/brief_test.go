package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withBrief(t *testing.T, f *realFixture, accounts ...string) *BriefService {
	t.Helper()
	withDeliveries(t, f, accounts...)
	ctx, cancel := context.WithCancel(context.Background())
	bs := NewBriefService(ctx, f.svc, f.cfg, f.cfg.Paths.ConfigFile())
	f.svc.Brief = bs
	t.Cleanup(func() { cancel(); bs.Wait() })
	return bs
}

// addMail makes the fixture's book count as mail imported just now.
func addMail(t *testing.T, f *realFixture) {
	t.Helper()
	b := f.book(t, "A Wizard of Earthsea")
	full, err := f.db.ByPath(filepath.Join(f.root, "Le Guin", "Earthsea.epub"))
	if err != nil {
		t.Fatalf("%+v: %v", b, err)
	}
	full.Identifiers = map[string]string{"shelf": "mail:1"}
	full.AddedUnix = time.Now().Unix()
	if err := f.db.Upsert(full); err != nil {
		t.Fatal(err)
	}
}

func TestBriefSettingsOverREST(t *testing.T) {
	f := newRealFixture(t)
	withBrief(t, f, "x4", "kobo")

	var st BriefStatus
	f.getJSON(t, "/v1/brief", &st)
	// Two accounts and no default: say so before the first morning fails.
	if st.Enabled || st.Title != "Morning Brief" || st.Lookback != "24h" || !strings.Contains(st.Problem, "several accounts") {
		t.Errorf("status = %+v", st)
	}

	resp, body := f.do(t, "PATCH", "/v1/brief", "application/json", `{"time":"5:30","timezone":"America/New_York","account":"x4","lookback":"48h"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("patch: %d %s", resp.StatusCode, body)
	}
	st = BriefStatus{}
	json.Unmarshal(body, &st)
	if !st.Enabled || st.Time != "05:30" || st.DeliversTo != "x4" || st.Problem != "" || st.NextRun <= time.Now().Unix() || st.Lookback != "48h" {
		t.Errorf("patched = %+v", st)
	}
	saved, _ := os.ReadFile(f.cfg.Paths.ConfigFile())
	if !strings.HasPrefix(string(saved), "library_root") || !strings.Contains(string(saved), `account = "x4"`) {
		t.Errorf("config.toml:\n%s", saved)
	}

	for name, bad := range map[string]string{
		"nothing": `{}`, "time": `{"time":"half five"}`, "zone": `{"timezone":"Mars/Olympus"}`, "Go's own zone name": `{"timezone":"Local"}`,
		"account": `{"account":"nobody"}`, "lookback": `{"lookback":"5m"}`, "long lookback": `{"lookback":"9000h"}`,
		"title": `{"title":"two\nlines"}`, "unknown field": `{"enabled":true}`,
	} {
		if resp, b := f.do(t, "PATCH", "/v1/brief", "application/json", bad); resp.StatusCode != 400 {
			t.Errorf("%s: %d %s, want 400", name, resp.StatusCode, b)
		}
	}
	if now, _ := os.ReadFile(f.cfg.Paths.ConfigFile()); string(now) != string(saved) {
		t.Errorf("a refused change was saved:\n%s", now)
	}

	if resp, _ := f.do(t, "PATCH", "/v1/brief", "application/json", `{"time":""}`); resp.StatusCode != 200 {
		t.Errorf("off: %d", resp.StatusCode)
	}
	st = BriefStatus{}
	f.getJSON(t, "/v1/brief", &st)
	if st.Enabled || st.NextRun != 0 || st.Account != "x4" {
		t.Errorf("after off = %+v", st)
	}
}

func TestBuildBriefOverREST(t *testing.T) {
	f := newRealFixture(t)
	withBrief(t, f, "x4")
	build := func() BriefBuild {
		t.Helper()
		resp, body := f.do(t, "POST", "/v1/brief/build", "application/json", `{}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("build: %d %s", resp.StatusCode, body)
		}
		var b BriefBuild
		json.Unmarshal(body, &b)
		return b
	}
	if b := build(); b.Path != "" || b.Items != 0 {
		t.Errorf("with no mail = %+v", b)
	}
	addMail(t, f)
	if b := build(); b.Items != 1 || !b.Queued || b.Account != "x4" || b.BookID == 0 {
		t.Errorf("build = %+v", b)
	}
	if b := build(); !b.Existed || b.Queued {
		t.Errorf("second build = %+v", b)
	}
	var st BriefStatus
	f.getJSON(t, "/v1/brief", &st)
	if st.Building || st.Last == nil || !st.Last.Existed || st.Last.Finished == 0 {
		t.Errorf("status = %+v", st)
	}
}

// An LLM can take minutes. The client that asked must not have to wait, and
// giving up on it must not stop the build.
func TestSlowBriefBuildCarriesOn(t *testing.T) {
	f := newRealFixture(t)
	bs := withBrief(t, f, "x4")
	addMail(t, f)
	release := make(chan struct{})
	bs.Chat = func(context.Context, string, string, int) (string, error) {
		<-release
		return "Overview.", nil
	}
	res, err := bs.build(context.Background(), BriefOptions{}, 10*time.Millisecond)
	if err != nil || !res.Building {
		t.Fatalf("slow build = %+v, %v", res, err)
	}
	if st, _ := bs.Status(); !st.Building || st.Last != nil {
		t.Errorf("while building = %+v", st)
	}
	close(release)
	bs.Wait()
	if st, _ := bs.Status(); st.Building || st.Last == nil || !st.Last.Queued {
		t.Errorf("afterwards = %+v", st)
	}
}

// The point of keeping one copy of the settings: a schedule already running
// follows a change made by another process.
func TestRunFollowsTheConfigFile(t *testing.T) {
	f := newRealFixture(t)
	bs := withBrief(t, f, "x4")
	addMail(t, f)
	b := time.Now()
	now := make(chan time.Time, 1)
	now <- time.Date(b.Year(), b.Month(), b.Day(), 12, 0, 0, 0, time.UTC)
	bs.Now = func() time.Time { n := <-now; now <- n; return n }

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { bs.Run(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()

	at := "12:30"
	zone := "UTC"
	if _, err := bs.Update(BriefPatch{Time: &at, Timezone: &zone}); err != nil {
		t.Fatal(err)
	}
	// Each send waits for the one before to be taken, so after two the
	// schedule has been round once with the new time.
	bs.wake <- struct{}{}
	bs.wake <- struct{}{}
	n := <-now
	now <- n.Add(31 * time.Minute)
	bs.wake <- struct{}{}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, _ := bs.Status(); st.Last != nil {
			if st.Last.Error != "" {
				t.Fatalf("last = %+v", st.Last)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no brief was built at the new time")
}

func TestBriefOverMCP(t *testing.T) {
	f := newRealFixture(t)
	call := func(name, args string) string {
		t.Helper()
		_, out := f.rpc(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`)
		raw, _ := json.Marshal(out)
		return string(raw)
	}
	if out := call("get_brief", `{}`); !strings.Contains(out, "not available") {
		t.Errorf("without a brief service: %s", out)
	}
	withBrief(t, f, "x4")
	if out := call("update_brief", `{"time":"06:15"}`); !strings.Contains(out, `"time":"06:15"`) {
		t.Errorf("update_brief: %s", out)
	}
	if out := call("update_brief", `{"time":"noon"}`); !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "24-hour") {
		t.Errorf("bad update_brief: %s", out)
	}
	if out := call("get_brief", `{}`); !strings.Contains(out, `"delivers_to":"x4"`) {
		t.Errorf("get_brief: %s", out)
	}
	if out := call("build_brief", `{}`); !strings.Contains(out, `"items":0`) {
		t.Errorf("build_brief: %s", out)
	}
}
