package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
)

// RequestIDHeader carries the correlation id between services.
const RequestIDHeader = "X-Request-ID"

const maxRequestIDLen = 128

type ctxKey struct{}

type resultKey struct{}

// setResult records the business outcome of a request (e.g. "redirect",
// "form", "gone") for the access log.
func setResult(r *http.Request, result string) {
	if p, ok := r.Context().Value(resultKey{}).(*string); ok {
		*p = result
	}
}

// RequestIDFromContext returns the request id stored by the middleware,
// or an empty string.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

// withRequestID reuses a well-formed incoming X-Request-ID or generates a new
// one, stores it in the context and echoes it in the response.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if !validRequestID(id) {
			id = newRequestID()
		}
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

func validRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLen {
		return false
	}
	for _, c := range []byte(id) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

func newRequestID() string {
	var b [16]byte
	// crypto/rand.Read never returns an error on supported platforms.
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// statusRecorder captures the response status and the time of the last
// write for the access log and metrics.
type statusRecorder struct {
	http.ResponseWriter
	status    int
	lastWrite time.Time
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.lastWrite = time.Now()
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.lastWrite = time.Now()
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// withAccessLog writes one record per request and records request metrics.
// Query strings, headers and bodies are not logged: they may carry secrets.
//
// The duration is measured until the last write of the response, not until
// the handler returns: after a 302 the handler still publishes the visit
// event, which the visitor does not wait for (spec 11.1 measures the redirect).
func withAccessLog(logger *slog.Logger, m *metrics.Metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		result := ""
		r = r.WithContext(context.WithValue(r.Context(), resultKey{}, &result))
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		end := rec.lastWrite
		if end.IsZero() {
			end = time.Now()
		}
		duration := end.Sub(start)
		route := routeOf(r)
		m.ObserveRequest(route, status, result, duration)
		level := slog.LevelInfo
		probe := r.Pattern == "GET "+HealthPath || r.Pattern == "GET "+ReadyPath || r.Pattern == "GET "+MetricsPath
		switch {
		case probe && status == http.StatusOK:
			// Probes run every few seconds; keep them out of info logs.
			level = slog.LevelDebug
		case probe:
			// A dependency is down; the failed check is logged separately.
			level = slog.LevelWarn
		case status >= http.StatusInternalServerError:
			level = slog.LevelError
		}
		attrs := []slog.Attr{
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("method", r.Method),
			slog.String("route", route),
			slog.Int("status", status),
			slog.Float64("duration_ms", float64(duration.Microseconds())/1000),
		}
		if result != "" {
			attrs = append(attrs, slog.String("result", result))
		}
		logger.LogAttrs(r.Context(), level, "http request", attrs...)
	})
}

// routeOf returns the matched mux pattern so that log cardinality stays low
// and user-supplied paths (short codes) are not logged verbatim.
func routeOf(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	return "unmatched"
}

// withRecover turns a panic into a 500 response without exposing details:
// an HTML page on public paths (visitors use a browser) and the JSON error
// format on service paths under ServicePrefix.
func withRecover(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v) // let net/http abort the response silently
			}
			logger.LogAttrs(r.Context(), slog.LevelError, "panic recovered",
				slog.String("request_id", RequestIDFromContext(r.Context())),
				slog.Any("panic", v),
			)
			if strings.HasPrefix(r.URL.Path, ServicePrefix) {
				writeError(w, http.StatusInternalServerError, CodeInternalError, "Internal server error.")
				return
			}
			renderMessage(w, http.StatusInternalServerError, pageInternalError)
		}()
		next.ServeHTTP(w, r)
	})
}
