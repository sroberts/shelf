package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/sroberts/shelf/internal/outpost"
	"github.com/sroberts/shelf/internal/push"
)

type fakeNotifier struct {
	mu   sync.Mutex
	sent []push.Notification
}

func (n *fakeNotifier) Send(_ context.Context, p push.Notification) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, p)
	return 1, nil
}

func (n *fakeNotifier) all() []push.Notification {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]push.Notification(nil), n.sent...)
}

// startJobAs starts a sync as the fixture's account, signed in through the
// gateway when viaOutpost.
func startJobAs(t *testing.T, f *realFixture, body string, viaOutpost bool) Job {
	t.Helper()
	req, _ := http.NewRequest("POST", f.srv.URL+"/v1/devices/card/sync", strings.NewReader(body))
	req.SetBasicAuth("reader", "pw")
	req.Header.Set("Content-Type", "application/json")
	if viaOutpost {
		req.Header.Set("X-Test-Outpost", "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 202 {
		t.Fatalf("start: %d %s", resp.StatusCode, b)
	}
	var j Job
	json.Unmarshal(b, &j)
	return j
}

// A finished sync tells the Outpost user who started it, and nobody else: not
// for a preview, and not for a shelf account, whose name may belong to
// someone else in Outpost.
func TestSyncNotifiesWhoeverStartedIt(t *testing.T) {
	f := newRealFixture(t)
	notes := &fakeNotifier{}
	f.svc.Sync.Push = notes

	waitJob(t, f, startJobAs(t, f, `{"dry_run":true}`, true).ID)
	run := waitJob(t, f, startJobAs(t, f, `{}`, true).ID)
	if run.State != JobDone {
		t.Fatalf("run = %+v", run)
	}
	waitJob(t, f, startJobAs(t, f, `{}`, false).ID)
	f.svc.Sync.Wait() // every job, and so every send, has ended

	got := notes.all()
	if len(got) != 1 {
		t.Fatalf("sent %d notifications, want 1 (the Outpost user's real sync): %+v", len(got), got)
	}
	n := got[0]
	if len(n.To) != 1 || n.To[0] != "reader" || n.Title != "Synced to card" || n.Body != "2 books sent." ||
		n.Path != "/devices" || n.Tag != "sync-card" {
		t.Errorf("notification = %+v", n)
	}
}

// What a lock screen shows: counts and the reader's name, never an error's
// detail, which can name hosts and files.
func TestSyncNotificationWording(t *testing.T) {
	for _, tt := range []struct {
		job         Job
		title, body string
	}{
		{Job{Device: "x4", State: JobDone, Plan: &PlanSummary{}}, "Synced to x4", "Already up to date."},
		{Job{Device: "x4", State: JobDone, Plan: &PlanSummary{Uploads: 1, Deletes: 3}}, "Synced to x4", "1 book sent, 3 books removed."},
		{Job{Device: "x4", State: JobFailed, Result: &JobResult{Completed: 8, Failed: 2}}, "Sync to x4 failed", "2 of 10 changes failed. Open shelf to see which."},
		{Job{Device: "x4", State: JobFailed, Error: "dial tcp 192.168.0.17:80: no route to host"}, "Sync to x4 failed", "Open shelf to see what went wrong."},
	} {
		n := syncNotification(tt.job)
		if n.Title != tt.title || n.Body != tt.body {
			t.Errorf("%+v: got %q / %q, want %q / %q", tt.job, n.Title, n.Body, tt.title, tt.body)
		}
	}
}

// A job outlives the request that started it, but its log lines keep the
// gateway's request id, so the click can be followed into the sync.
func TestSyncJobLogsCarryTheRequestID(t *testing.T) {
	f := newRealFixture(t)
	var buf bytes.Buffer
	f.svc.Sync.Log = slog.New(outpost.LogHandler(slog.NewJSONHandler(&buf, nil)))

	ctx := outpost.ContextWithRequestID(context.Background(), "9f3a2c")
	j, err := f.svc.StartSync(ctx, SyncRequest{Device: "card", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, f, j.ID)
	f.svc.Sync.Wait()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want a started and an ended line, got:\n%s", buf.String())
	}
	for _, l := range lines {
		var rec map[string]any
		json.Unmarshal([]byte(l), &rec)
		if rec["request_id"] != "9f3a2c" || rec["job"] != j.ID {
			t.Errorf("log line without the request id or job: %s", l)
		}
	}
}
