package outpost

import (
	"context"
	"log/slog"
	"net/http"
)

// HeaderRequestID is the gateway's id for a request (spec §3). It is in the
// gateway's access log and its own, so an admin can follow one request from
// the gateway into shelf's log by searching every log for it.
const HeaderRequestID = "X-Outpost-Request-Id"

type requestIDKey struct{}

// WithRequestID puts the gateway's request id, when there is one, into the
// request's context, where LogHandler finds it. A request on a public path
// carries none, and nothing here depends on one being present.
func WithRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := r.Header.Get(HeaderRequestID); validRequestID(id) {
			r = r.WithContext(ContextWithRequestID(r.Context(), id))
		}
		next.ServeHTTP(w, r)
	})
}

// ContextWithRequestID carries id into ctx: for work a request starts that
// outlives it, such as a sync job, so its log lines still name the request.
func ContextWithRequestID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID is the gateway's id for the request ctx belongs to, or "".
func RequestID(ctx context.Context) string {
	s, _ := ctx.Value(requestIDKey{}).(string)
	return s
}

// validRequestID admits the short token the gateway sends. The gateway sets
// it, but anything on the machine can reach the loopback port and set it too,
// so it is bounded and kept to characters that need no escaping: it is a label
// for searching logs, never something to trust.
func validRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// LogHandler adds request_id to every record logged with a context that
// carries one (logger.InfoContext(r.Context(), …)).
func LogHandler(h slog.Handler) slog.Handler { return requestIDHandler{h} }

type requestIDHandler struct{ slog.Handler }

func (h requestIDHandler) Handle(ctx context.Context, rec slog.Record) error {
	if id := RequestID(ctx); id != "" {
		rec = rec.Clone()
		rec.AddAttrs(slog.String("request_id", id))
	}
	return h.Handler.Handle(ctx, rec)
}

func (h requestIDHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return requestIDHandler{h.Handler.WithAttrs(attrs)}
}

func (h requestIDHandler) WithGroup(name string) slog.Handler {
	return requestIDHandler{h.Handler.WithGroup(name)}
}
