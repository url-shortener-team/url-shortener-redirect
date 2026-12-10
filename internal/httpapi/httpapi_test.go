package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/logging"
	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
)

func newTestHandler(t *testing.T) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	return NewHandler(logging.New(&buf, slog.LevelDebug), testDeps(&stubLink{})), &buf
}

func decode[T any](t *testing.T, body io.Reader) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(body).Decode(&v); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return v
}

func logRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		out = append(out, rec)
	}
	return out
}

func TestHealth(t *testing.T) {
	h, logs := newTestHandler(t)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, HealthPath, nil))

	if rr.Code != http.StatusOK {
		t.Fatalf("status %d", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type %q", ct)
	}
	if got := decode[HealthResponse](t, rr.Body); got.Status != "ok" {
		t.Fatalf("body %+v", got)
	}

	recs := logRecords(t, logs)
	if len(recs) != 1 {
		t.Fatalf("want 1 access log record, got %d", len(recs))
	}
	rec := recs[0]
	if rec["route"] != "GET "+HealthPath || rec["status"] != float64(200) || rec["method"] != "GET" || rec["level"] != "DEBUG" {
		t.Fatalf("unexpected access log: %v", rec)
	}
	if rec["request_id"] == "" || rec["request_id"] != rr.Header().Get(RequestIDHeader) {
		t.Fatalf("request_id mismatch: log %v, header %q", rec["request_id"], rr.Header().Get(RequestIDHeader))
	}
}

func TestUnknownPathReturnsNotFoundPage(t *testing.T) {
	for _, path := range []string{"/", "/a/b?token=abc", "/_/unknown"} {
		t.Run(path, func(t *testing.T) {
			h, logs := newTestHandler(t)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))

			if rr.Code != http.StatusNotFound {
				t.Fatalf("status %d", rr.Code)
			}
			if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Fatalf("content type %q", ct)
			}
			// The user-supplied path and query must not leak into logs.
			if s := logs.String(); strings.Contains(s, "token=abc") || strings.Contains(s, "/a/b") {
				t.Fatalf("path leaked into logs: %s", s)
			}
			if recs := logRecords(t, logs); len(recs) != 1 || recs[0]["result"] != "not_found" || recs[0]["route"] != "/" {
				t.Fatalf("unexpected access log: %v", recs)
			}
		})
	}
}

func TestRequestID(t *testing.T) {
	tests := []struct {
		name     string
		incoming string
		keep     bool
	}{
		{"valid incoming id is reused", "abc-123_X.y", true},
		{"missing id is generated", "", false},
		{"id with spaces is replaced", "bad id", false},
		{"id with newline is replaced", "bad\nid", false},
		{"too long id is replaced", strings.Repeat("a", maxRequestIDLen+1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _ := newTestHandler(t)
			req := httptest.NewRequest(http.MethodGet, HealthPath, nil)
			if tt.incoming != "" {
				req.Header.Set(RequestIDHeader, tt.incoming)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			got := rr.Header().Get(RequestIDHeader)
			if tt.keep && got != tt.incoming {
				t.Fatalf("got %q, want %q", got, tt.incoming)
			}
			if !tt.keep && (got == tt.incoming || len(got) != 32 || !validRequestID(got)) {
				t.Fatalf("expected a fresh 32-char id, got %q", got)
			}
		})
	}
}

func panicking(t *testing.T) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	logger := logging.New(&buf, slog.LevelDebug)
	return withRequestID(withAccessLog(logger, metrics.New(), withRecover(logger, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("db password is hunter2")
	})))), &buf
}

func TestRecoverPublicPathReturnsHTML500(t *testing.T) {
	h, logs := panicking(t)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/Abc123", nil))

	assertHTMLPage(t, rr, http.StatusInternalServerError, "Внутренняя ошибка")
	if strings.Contains(rr.Body.String(), "hunter2") {
		t.Fatal("panic value leaked to client")
	}
	recs := logRecords(t, logs)
	if len(recs) != 2 || recs[0]["msg"] != "panic recovered" || recs[1]["status"] != float64(500) || recs[1]["level"] != "ERROR" {
		t.Fatalf("unexpected logs: %v", recs)
	}
}

func TestRecoverServicePathReturnsJSON500(t *testing.T) {
	h, _ := panicking(t)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, HealthPath, nil))

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "hunter2") {
		t.Fatal("panic value leaked to client")
	}
	if got := decode[ErrorResponse](t, rr.Body); got.Code != CodeInternalError {
		t.Fatalf("body %+v", got)
	}
}

func TestRecoverRepanicsOnAbortHandler(t *testing.T) {
	h := withRecover(logging.New(io.Discard, slog.LevelInfo), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer func() {
		v := recover()
		if err, ok := v.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
			t.Fatalf("expected ErrAbortHandler to propagate, got %v", v)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestServeAndGracefulShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logger := logging.New(io.Discard, slog.LevelInfo)
	srv := NewServer(ln.Addr().String(), NewHandler(logger, testDeps(&stubLink{})), logger)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, srv, ln, 5*time.Second) }()

	checkCtx, checkCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer checkCancel()
	if err := CheckHealth(checkCtx, ln.Addr().String()); err != nil {
		t.Fatalf("CheckHealth: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down")
	}
}

func TestServeReturnsErrorWhenListenerClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	logger := logging.New(io.Discard, slog.LevelInfo)
	srv := NewServer("", NewHandler(logger, testDeps(&stubLink{})), logger)
	if err := Serve(context.Background(), srv, ln, time.Second); err == nil {
		t.Fatal("expected error")
	}
}

func TestCheckHealth(t *testing.T) {
	t.Run("rejects non-200", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer ts.Close()
		if err := CheckHealth(context.Background(), ts.Listener.Addr().String()); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("maps wildcard host to loopback", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewUnstartedServer(NewHandler(logging.New(io.Discard, slog.LevelInfo), testDeps(&stubLink{})))
		ts.Listener = ln
		ts.Start()
		defer ts.Close()
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		if err := CheckHealth(context.Background(), ":"+port); err != nil {
			t.Fatalf("CheckHealth: %v", err)
		}
	})
	t.Run("rejects malformed address", func(t *testing.T) {
		if err := CheckHealth(context.Background(), "nope"); err == nil {
			t.Fatal("expected error")
		}
	})
}
