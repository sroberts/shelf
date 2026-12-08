package push

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSend(t *testing.T) {
	var got Notification
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/send" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"devices": 2}`))
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Token: "opush_x"}
	n, err := c.Send(context.Background(), Notification{
		To: []string{"alice"}, Title: strings.Repeat("t", 200), Body: "b", Path: "/devices", Tag: "sync-x4",
	})
	if err != nil || n != 2 {
		t.Fatalf("Send = %d, %v; want 2, nil", n, err)
	}
	if auth != "Bearer opush_x" {
		t.Errorf("Authorization = %q", auth)
	}
	if len([]rune(got.Title)) != maxTitle || !strings.HasSuffix(got.Title, "…") {
		t.Errorf("title not clipped to %d: %d runes", maxTitle, len([]rune(got.Title)))
	}
	if got.Path != "/devices" || got.Tag != "sync-x4" || got.To[0] != "alice" {
		t.Errorf("sent %+v", got)
	}
}

func TestSendRefusals(t *testing.T) {
	for _, tt := range []struct {
		status      int
		unavailable bool
	}{
		{http.StatusTooManyRequests, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusUnauthorized, false},
		{http.StatusBadRequest, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tt.status)
			_, _ = w.Write([]byte(`{"error": "nope"}`))
		}))
		_, err := (&Client{URL: srv.URL, Token: "t"}).Send(context.Background(), Notification{To: []string{"a"}, Title: "x"})
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "nope") {
			t.Errorf("%d: err = %v, want the server's message", tt.status, err)
		}
		if errors.Is(err, ErrUnavailable) != tt.unavailable {
			t.Errorf("%d: ErrUnavailable = %v, want %v", tt.status, errors.Is(err, ErrUnavailable), tt.unavailable)
		}
	}
}

// Leaving out "to" would notify everyone who can open shelf.
func TestSendNeedsARecipient(t *testing.T) {
	if _, err := (&Client{URL: "http://127.0.0.1:1", Token: "t"}).Send(context.Background(), Notification{Title: "x"}); err == nil {
		t.Fatal("sent with no recipient")
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv(EnvURL, "")
	t.Setenv(EnvToken, "")
	if FromEnv() != nil {
		t.Error("client without variables")
	}
	t.Setenv(EnvURL, "http://127.0.0.1:47903/")
	t.Setenv(EnvToken, "opush_x")
	if c := FromEnv(); c == nil || c.URL != "http://127.0.0.1:47903" {
		t.Errorf("FromEnv = %+v", c)
	}
}
