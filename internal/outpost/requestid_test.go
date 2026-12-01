package outpost

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestIDReachesTheLog(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(LogHandler(slog.NewJSONHandler(&buf, nil))).With("component", "api")
	h := WithRequestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		log.InfoContext(r.Context(), "handled")
	}))

	for _, tt := range []struct{ header, want string }{
		{"4be1f09a3c", "4be1f09a3c"},
		{"", ""},                      // a public path carries none
		{"a b\nforged=1", ""},         // not the gateway's shape
		{strings.Repeat("a", 65), ""}, // bounded
		{"req_1-Z", "req_1-Z"},
	} {
		buf.Reset()
		r := httptest.NewRequest("GET", "/v1/me", nil)
		if tt.header != "" {
			r.Header.Set(HeaderRequestID, tt.header)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		var rec map[string]any
		if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
			t.Fatalf("%q: %v: %s", tt.header, err, buf.String())
		}
		got, _ := rec["request_id"].(string)
		if got != tt.want {
			t.Errorf("header %q: request_id = %q, want %q", tt.header, got, tt.want)
		}
		if rec["component"] != "api" {
			t.Errorf("attrs from With lost: %s", buf.String())
		}
	}
}
