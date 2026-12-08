// Package push sends notifications through Outpost (spec §17): to the phones
// and computers of the people who use shelf, named by their Outpost username.
//
// Like AI and mail, notifications are an enhancement. Unset variables mean
// there are none (the gateway is off, or the operator has given push services
// no contact), and a refused send is logged by the caller and otherwise
// ignored: no notification failure may fail a sync or the healthcheck.
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Environment variables Outpost injects under the login gateway.
const (
	EnvURL   = "OUTPOST_PUSH_URL"
	EnvToken = "OUTPOST_PUSH_TOKEN"
)

// Field limits from the spec, enforced here so an over-long device name
// shortens a notification rather than losing it to a 400.
const (
	maxTitle = 120
	maxBody  = 1000
)

// Notification is one send. Everything in Title and Body is shown on a lock
// screen to whoever holds the phone, so it says what happened, never anything
// private; the detail is behind Path, which opens shelf behind the login.
type Notification struct {
	// To is Outpost usernames. Empty would send to everyone who can open
	// shelf, which nothing in shelf wants, so Send refuses it.
	To    []string `json:"to"`
	Title string   `json:"title"`
	Body  string   `json:"body,omitempty"`
	// Path is where tapping it goes: a path on shelf's own host.
	Path string `json:"path,omitempty"`
	// Tag replaces the last notification with the same tag on a device,
	// rather than stacking beside it.
	Tag string `json:"tag,omitempty"`
}

// Client sends to Outpost's push endpoint.
type Client struct {
	URL   string
	Token string
	HTTP  *http.Client
}

// FromEnv returns a client when Outpost has given shelf notifications, or nil.
func FromEnv() *Client {
	u, tok := strings.TrimSpace(os.Getenv(EnvURL)), strings.TrimSpace(os.Getenv(EnvToken))
	if u == "" || tok == "" {
		return nil
	}
	return &Client{URL: strings.TrimRight(u, "/"), Token: tok}
}

// ErrUnavailable is a send Outpost could not take now: the gateway is not up
// yet (503) or shelf has sent too many this hour (429). Neither is worth a
// retry for a notification, which is stale by the time either clears.
var ErrUnavailable = errors.New("notifications unavailable")

// Send queues n for every device its users have turned notifications on for.
// It reports how many devices that was; 0 is a normal answer, since whether
// someone has notifications on is theirs and Outpost does not say.
func (c *Client) Send(ctx context.Context, n Notification) (int, error) {
	if len(n.To) == 0 {
		return 0, errors.New("push: no recipient")
	}
	n.Title = clip(n.Title, maxTitle)
	n.Body = clip(n.Body, maxBody)
	body, err := json.Marshal(n)
	if err != nil {
		return 0, err
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/v1/send", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, fmt.Errorf("push: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))

	switch resp.StatusCode {
	case http.StatusAccepted, http.StatusOK:
		var out struct {
			Devices int `json:"devices"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.Devices, nil
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return 0, fmt.Errorf("%w: %s", ErrUnavailable, message(resp.StatusCode, raw))
	default:
		return 0, fmt.Errorf("push: %s", message(resp.StatusCode, raw))
	}
}

func message(status int, raw []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		return fmt.Sprintf("%d %s", status, e.Error)
	}
	return fmt.Sprintf("%d %s", status, http.StatusText(status))
}

// clip shortens s to at most n characters, ending in an ellipsis.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
