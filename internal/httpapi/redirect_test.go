package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/logging"
)

// stubLink is a fake Link Service that returns a fixed decision and records calls.
type stubLink struct {
	mu       sync.Mutex
	decision linkclient.Decision
	err      error
	calls    []stubCall
}

type stubCall struct {
	shortCode, requestID string
	password             *string
}

func (s *stubLink) Authorize(_ context.Context, shortCode string, password *string, requestID string) (linkclient.Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, stubCall{shortCode: shortCode, requestID: requestID, password: password})
	return s.decision, s.err
}

func (s *stubLink) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func serve(t *testing.T, link *stubLink, method, path string) (*httptest.ResponseRecorder, []map[string]any) {
	t.Helper()
	var logs bytes.Buffer
	h := NewHandler(logging.New(&logs, slog.LevelDebug), testDeps(link))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(method, path, nil))
	return rr, logRecords(t, &logs)
}

func accessLog(t *testing.T, recs []map[string]any) map[string]any {
	t.Helper()
	for _, r := range recs {
		if r["msg"] == "http request" {
			return r
		}
	}
	t.Fatalf("no access log record in %v", recs)
	return nil
}

func assertPublicHeaders(t *testing.T, h http.Header) {
	t.Helper()
	if h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing public headers: %v", h)
	}
}

func assertHTMLPage(t *testing.T, rr *httptest.ResponseRecorder, status int, contains string) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status %d, want %d", rr.Code, status)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("content type %q", ct)
	}
	if csp := rr.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("CSP %q", csp)
	}
	if rr.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("missing X-Frame-Options")
	}
	assertPublicHeaders(t, rr.Header())
	if !strings.Contains(rr.Body.String(), contains) {
		t.Fatalf("body does not contain %q:\n%s", contains, rr.Body.String())
	}
}

func TestGetAllowedRedirects302(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{
		Outcome: linkclient.Allowed, LinkID: "id", OriginalURL: "https://example.com/article/123?x=1",
	}}
	rr, logs := serve(t, link, http.MethodGet, "/docs2026")

	if rr.Code != http.StatusFound {
		t.Fatalf("status %d, want 302", rr.Code)
	}
	if loc := rr.Header().Get("Location"); loc != "https://example.com/article/123?x=1" {
		t.Fatalf("Location %q", loc)
	}
	assertPublicHeaders(t, rr.Header())

	if link.callCount() != 1 {
		t.Fatalf("authorize calls: %d", link.callCount())
	}
	call := link.calls[0]
	if call.shortCode != "docs2026" || call.password != nil {
		t.Fatalf("unexpected authorize call: %+v", call)
	}
	if call.requestID == "" || call.requestID != rr.Header().Get(RequestIDHeader) {
		t.Fatalf("request id not forwarded: %q vs %q", call.requestID, rr.Header().Get(RequestIDHeader))
	}

	rec := accessLog(t, logs)
	if rec["result"] != "redirect" || rec["route"] != "GET /{code}" || rec["status"] != float64(302) {
		t.Fatalf("access log %v", rec)
	}
}

func TestGetDecisions(t *testing.T) {
	tests := []struct {
		name     string
		decision linkclient.Decision
		status   int
		contains string
		result   string
	}{
		{"password required shows form", linkclient.Decision{Outcome: linkclient.PasswordRequired}, http.StatusOK, `action="/Abc123/unlock"`, "form"},
		{"password invalid without password shows form", linkclient.Decision{Outcome: linkclient.PasswordInvalid}, http.StatusOK, `type="password"`, "form"},
		{"not found", linkclient.Decision{Outcome: linkclient.NotFound}, http.StatusNotFound, "Ссылка не найдена", "not_found"},
		{"revoked", linkclient.Decision{Outcome: linkclient.Gone, Reason: "link_revoked"}, http.StatusGone, "Ссылка недоступна", "gone"},
		{"expired", linkclient.Decision{Outcome: linkclient.Gone, Reason: "link_expired"}, http.StatusGone, "Ссылка недоступна", "gone"},
		{"limit reached", linkclient.Decision{Outcome: linkclient.Gone, Reason: "link_limit_reached"}, http.StatusGone, "Ссылка недоступна", "gone"},
		{"unknown outcome", linkclient.Decision{Outcome: linkclient.Outcome(42)}, http.StatusServiceUnavailable, "временно недоступен", "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr, logs := serve(t, &stubLink{decision: tt.decision}, http.MethodGet, "/Abc123")
			assertHTMLPage(t, rr, tt.status, tt.contains)
			if rr.Header().Get("Location") != "" {
				t.Fatal("non-redirect response must not have Location")
			}
			if rec := accessLog(t, logs); rec["result"] != tt.result {
				t.Fatalf("result %v, want %s", rec["result"], tt.result)
			}
		})
	}
}

func TestGetLinkFailureReturns503(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		logMsg  string
		logText string
	}{
		{"unavailable", fmt.Errorf("%w: timeout", linkclient.ErrUnavailable), "link service authorize failed", "timeout"},
		{"bad service token", linkclient.ErrUnauthorized, "link service rejected the service token: check INTERNAL_SERVICE_TOKEN", "rejected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr, logs := serve(t, &stubLink{err: tt.err}, http.MethodGet, "/Abc123")
			assertHTMLPage(t, rr, http.StatusServiceUnavailable, "временно недоступен")
			if strings.Contains(rr.Body.String(), tt.logText) {
				t.Fatal("internal error details leaked to visitor")
			}
			var found bool
			for _, r := range logs {
				if r["msg"] == tt.logMsg && r["level"] == "ERROR" && strings.Contains(fmt.Sprint(r["error"]), tt.logText) && r["request_id"] != "" {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected error log %q, got %v", tt.logMsg, logs)
			}
			if rec := accessLog(t, logs); rec["result"] != "error" || rec["level"] != "ERROR" {
				t.Fatalf("access log %v", rec)
			}
		})
	}
}

func TestGetClientGoneIsWarning(t *testing.T) {
	var logs bytes.Buffer
	link := &stubLink{err: fmt.Errorf("%w: %w", linkclient.ErrUnavailable, context.Canceled)}
	h := NewHandler(logging.New(&logs, slog.LevelDebug), testDeps(link))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/Abc123", nil).WithContext(ctx))

	for _, r := range logRecords(t, &logs) {
		if r["msg"] == "client closed request during authorize" && r["level"] == "WARN" {
			return
		}
	}
	t.Fatalf("expected warning, got %s", logs.String())
}

func TestGetInvalidShortCodeSkipsLinkService(t *testing.T) {
	for _, path := range []string{
		"/ab",                         // too short
		"/" + strings.Repeat("a", 33), // too long
		"/abc-def",                    // dash
		"/abc_def",                    // underscore
		"/abc%20def",                  // space
		"/%D0%BF%D1%80%D0%B8%D0%B2",   // cyrillic
		"/abc.def",                    // dot
	} {
		t.Run(path, func(t *testing.T) {
			link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, OriginalURL: "https://x.test"}}
			rr, _ := serve(t, link, http.MethodGet, path)
			assertHTMLPage(t, rr, http.StatusNotFound, "Ссылка не найдена")
			if link.callCount() != 0 {
				t.Fatal("Link Service must not be called for an invalid short code")
			}
		})
	}
}

func TestGetValidShortCodeBounds(t *testing.T) {
	for _, code := range []string{"abc", "ABC", "a1B", strings.Repeat("Z9", 16)} {
		link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, OriginalURL: "https://x.test"}}
		if rr, _ := serve(t, link, http.MethodGet, "/"+code); rr.Code != http.StatusFound {
			t.Fatalf("%s: status %d", code, rr.Code)
		}
	}
}

func TestHeadDoesNotConsumeUse(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, OriginalURL: "https://x.test"}}
	rr, logs := serve(t, link, http.MethodHead, "/Abc123")
	if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("status %d, Allow %q", rr.Code, rr.Header().Get("Allow"))
	}
	if link.callCount() != 0 {
		t.Fatal("HEAD must not call authorize")
	}
	if rec := accessLog(t, logs); rec["result"] != "method_not_allowed" {
		t.Fatalf("access log %v", rec)
	}
}

func TestHealthPathIsNotAShortCode(t *testing.T) {
	link := &stubLink{}
	rr, _ := serve(t, link, http.MethodGet, HealthPath)
	if rr.Code != http.StatusOK || link.callCount() != 0 {
		t.Fatalf("status %d, calls %d", rr.Code, link.callCount())
	}
}

func TestShortCodeNotLogged(t *testing.T) {
	var logs bytes.Buffer
	link := &stubLink{err: errors.New("boom")}
	h := NewHandler(logging.New(&logs, slog.LevelDebug), testDeps(link))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/VerySecretCode1", nil))
	if strings.Contains(logs.String(), "VerySecretCode1") {
		t.Fatalf("short code leaked into logs: %s", logs.String())
	}
}

func TestPasswordFormEscapesNothingUnsafe(t *testing.T) {
	// The short code is validated before rendering; the form must post to
	// the unlock endpoint of the same code and contain no script.
	rr, _ := serve(t, &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordRequired}}, http.MethodGet, "/Abc123")
	body := rr.Body.String()
	if !strings.Contains(body, `method="post"`) || strings.Contains(body, "<script") {
		t.Fatalf("unexpected form:\n%s", body)
	}
}

func TestPasswordFormCSPAllowsRedirectToOriginalURL(t *testing.T) {
	// Chrome and Safari check form-action against the redirects that follow
	// a form post too: after unlock the 302 leads to the original URL on any
	// http(s) host, so form-action 'self' alone blocks it.
	rr, _ := serve(t, &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordRequired}}, http.MethodGet, "/Abc123")
	csp := rr.Header().Get("Content-Security-Policy")
	var formAction []string
	for directive := range strings.SplitSeq(csp, ";") {
		if fields := strings.Fields(directive); len(fields) > 0 && fields[0] == "form-action" {
			formAction = fields[1:]
		}
	}
	want := []string{"'self'", "http:", "https:"}
	if strings.Join(formAction, " ") != strings.Join(want, " ") {
		t.Fatalf("form-action %q, want %q (CSP %q)", formAction, want, csp)
	}
	for _, directive := range []string{"default-src 'none'", "base-uri 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, directive) {
			t.Fatalf("CSP %q lost %q", csp, directive)
		}
	}
}

// TestNoCacheRevocationAppliesImmediately covers spec 11.8 ("a stale cache
// must not allow a transition by a revoked/expired link") for Redirect
// Service: it keeps no cache, every request asks Link Service.
func TestNoCacheRevocationAppliesImmediately(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, LinkID: "id", OriginalURL: "https://x.test"}}
	h := NewHandler(logging.New(io.Discard, slog.LevelInfo), testDeps(link))
	get := func() int {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/Abc123", nil))
		return rr.Code
	}

	if code := get(); code != http.StatusFound {
		t.Fatalf("active link: status %d", code)
	}
	for _, reason := range []string{"link_revoked", "link_expired", "link_limit_reached"} {
		link.mu.Lock()
		link.decision = linkclient.Decision{Outcome: linkclient.Gone, Reason: reason}
		link.mu.Unlock()
		if code := get(); code != http.StatusGone {
			t.Fatalf("%s: status %d, want 410 on the very next request", reason, code)
		}
	}
	if link.callCount() != 4 {
		t.Fatalf("every request must reach Link Service, got %d calls for 4 requests", link.callCount())
	}
}

func TestGetPublishesVisitAfterRedirect(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, LinkID: "link-1", OriginalURL: "https://x.test"}}
	ev := &stubEvents{}
	h := NewHandler(logging.New(io.Discard, slog.LevelInfo), Deps{Link: link, Limiter: &stubLimiter{}, Events: ev})

	rr := httptest.NewRecorder()
	ev.onPublish = func() {
		// The visitor already has the redirect when the event is published.
		if !rr.Flushed || rr.Code != http.StatusFound || rr.Header().Get("Location") != "https://x.test" {
			t.Errorf("response not sent before publish: flushed=%v code=%d", rr.Flushed, rr.Code)
		}
	}
	before := time.Now()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/Abc123", nil))

	v := ev.published()
	if len(v) != 1 {
		t.Fatalf("published %d events, want 1", len(v))
	}
	if v[0].LinkID != "link-1" || v[0].RequestID == "" || v[0].RequestID != rr.Header().Get(RequestIDHeader) {
		t.Fatalf("visit %+v", v[0])
	}
	if v[0].VisitedAt.Before(before) || v[0].VisitedAt.After(time.Now()) {
		t.Fatalf("visited_at %v out of request window", v[0].VisitedAt)
	}
}

func TestGetPublishesNothingWithoutRedirect(t *testing.T) {
	for _, d := range []linkclient.Decision{
		{Outcome: linkclient.PasswordRequired},
		{Outcome: linkclient.NotFound},
		{Outcome: linkclient.Gone, Reason: "link_revoked"},
	} {
		ev := &stubEvents{}
		h := NewHandler(logging.New(io.Discard, slog.LevelInfo), Deps{Link: &stubLink{decision: d}, Limiter: &stubLimiter{}, Events: ev})
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/Abc123", nil))
		if n := len(ev.published()); n != 0 {
			t.Fatalf("%s: published %d events", d.Outcome, n)
		}
	}
	ev := &stubEvents{}
	h := NewHandler(logging.New(io.Discard, slog.LevelInfo), Deps{Link: &stubLink{err: linkclient.ErrUnavailable}, Limiter: &stubLimiter{}, Events: ev})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/Abc123", nil))
	if n := len(ev.published()); n != 0 {
		t.Fatalf("link failure: published %d events", n)
	}
}

func TestGetPublishFailureStillRedirects(t *testing.T) {
	var logs bytes.Buffer
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, LinkID: "link-1", OriginalURL: "https://x.test"}}
	ev := &stubEvents{err: errors.New("rabbitmq not connected")}
	h := NewHandler(logging.New(&logs, slog.LevelDebug), Deps{Link: link, Limiter: &stubLimiter{}, Events: ev})

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/Abc123", nil))
	if rr.Code != http.StatusFound {
		t.Fatalf("status %d", rr.Code)
	}
	var lost bool
	for _, r := range logRecords(t, &logs) {
		if r["msg"] == "visit event lost" && r["level"] == "WARN" && r["link_id"] == "link-1" && r["error"] == "rabbitmq not connected" {
			lost = true
		}
	}
	if !lost {
		t.Fatalf("lost event not logged: %s", logs.String())
	}
}
