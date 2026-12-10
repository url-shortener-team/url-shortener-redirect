package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/events"
	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/logging"
)

// stubLimiter is a fake UnlockLimiter with fixed answers that records calls.
type stubLimiter struct {
	mu         sync.Mutex
	blocked    time.Duration // returned by Blocked
	failBlock  time.Duration // returned by Fail
	blockedErr error
	failErr    error
	resetErr   error
	calls      []string // "blocked:<key>", "fail:<key>", "reset:<key>"
}

func (s *stubLimiter) record(op, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, op+":"+key)
}

func (s *stubLimiter) Blocked(_ context.Context, key string) (time.Duration, error) {
	s.record("blocked", key)
	return s.blocked, s.blockedErr
}

func (s *stubLimiter) Fail(_ context.Context, key string) (time.Duration, error) {
	s.record("fail", key)
	return s.failBlock, s.failErr
}

func (s *stubLimiter) Reset(_ context.Context, key string) error {
	s.record("reset", key)
	return s.resetErr
}

func (s *stubLimiter) ops() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func testDeps(link *stubLink) Deps {
	return Deps{Link: link, Limiter: &stubLimiter{}, Events: &stubEvents{}}
}

// stubEvents is a fake VisitPublisher that records visits. onPublish, if
// set, runs inside Publish (e.g. to inspect the response state).
type stubEvents struct {
	mu        sync.Mutex
	visits    []events.Visit
	err       error
	onPublish func()
}

func (s *stubEvents) Publish(_ context.Context, v events.Visit) (string, error) {
	if s.onPublish != nil {
		s.onPublish()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.visits = append(s.visits, v)
	return "01939f2c-7b1e-7cc4-9a51-3b2f4c8d9e10", s.err
}

func (s *stubEvents) published() []events.Visit {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]events.Visit(nil), s.visits...)
}

const (
	testCode     = "Abc123"
	testPassword = "correct horse battery staple"
	testRemoteIP = "192.0.2.1" // httptest.NewRequest default RemoteAddr
	testKey      = testCode + "|" + testRemoteIP
)

type unlockCase struct {
	link    *stubLink
	limiter *stubLimiter
	events  *stubEvents
	trusted []netip.Prefix
	path    string
	body    string
	setup   func(*http.Request)
}

func postUnlock(t *testing.T, c unlockCase) (*httptest.ResponseRecorder, string) {
	t.Helper()
	if c.link == nil {
		c.link = &stubLink{}
	}
	if c.limiter == nil {
		c.limiter = &stubLimiter{}
	}
	if c.events == nil {
		c.events = &stubEvents{}
	}
	if c.path == "" {
		c.path = "/" + testCode + "/unlock"
	}
	var logs bytes.Buffer
	h := NewHandler(logging.New(&logs, slog.LevelDebug), Deps{Link: c.link, Limiter: c.limiter, Events: c.events, TrustedProxies: c.trusted})
	req := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(c.body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.setup != nil {
		c.setup(req)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if strings.Contains(logs.String(), testPassword) {
		t.Fatalf("password leaked into logs: %s", logs.String())
	}
	return rr, logs.String()
}

func form(password string) string { return url.Values{"password": {password}}.Encode() }

func resultOf(t *testing.T, logs string) any {
	t.Helper()
	return accessLog(t, logRecords(t, bytes.NewBufferString(logs)))["result"]
}

func TestUnlockCorrectPasswordRedirects(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, LinkID: "id", OriginalURL: "https://example.com/p"}}
	lim := &stubLimiter{}
	rr, logs := postUnlock(t, unlockCase{link: link, limiter: lim, body: form(testPassword)})

	if rr.Code != http.StatusFound || rr.Header().Get("Location") != "https://example.com/p" {
		t.Fatalf("status %d, Location %q", rr.Code, rr.Header().Get("Location"))
	}
	assertPublicHeaders(t, rr.Header())
	if link.callCount() != 1 || link.calls[0].password == nil || *link.calls[0].password != testPassword || link.calls[0].shortCode != testCode {
		t.Fatalf("unexpected authorize calls: %+v", link.calls)
	}
	if got, want := lim.ops(), []string{"blocked:" + testKey, "reset:" + testKey}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("limiter calls %v, want %v", got, want)
	}
	if resultOf(t, logs) != "redirect" {
		t.Fatalf("logs: %s", logs)
	}
}

func TestUnlockWrongPassword(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordInvalid}}
	lim := &stubLimiter{}
	rr, logs := postUnlock(t, unlockCase{link: link, limiter: lim, body: form(testPassword)})

	assertHTMLPage(t, rr, http.StatusUnauthorized, formHintWrong)
	if !strings.Contains(rr.Body.String(), `action="/Abc123/unlock"`) {
		t.Fatal("form must be shown again")
	}
	if strings.Contains(rr.Body.String(), testPassword) {
		t.Fatal("password echoed back into the page")
	}
	if got, want := lim.ops(), []string{"blocked:" + testKey, "fail:" + testKey}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("limiter calls %v, want %v", got, want)
	}
	if resultOf(t, logs) != "password_invalid" {
		t.Fatalf("logs: %s", logs)
	}
}

func TestUnlockWrongPasswordReachesLimit(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordInvalid}}
	rr, logs := postUnlock(t, unlockCase{link: link, limiter: &stubLimiter{failBlock: 15 * time.Minute}, body: form(testPassword)})

	assertHTMLPage(t, rr, http.StatusTooManyRequests, "через 15 мин")
	if rr.Header().Get("Retry-After") != "900" {
		t.Fatalf("Retry-After %q", rr.Header().Get("Retry-After"))
	}
	if resultOf(t, logs) != "rate_limited" || !strings.Contains(logs, "unlock attempts limit reached") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestUnlockBlockedSkipsLinkService(t *testing.T) {
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, OriginalURL: "https://x.test"}}
	lim := &stubLimiter{blocked: 90*time.Second + 500*time.Millisecond}
	rr, logs := postUnlock(t, unlockCase{link: link, limiter: lim, body: form(testPassword)})

	assertHTMLPage(t, rr, http.StatusTooManyRequests, "через 2 мин")
	if rr.Header().Get("Retry-After") != "91" {
		t.Fatalf("Retry-After %q", rr.Header().Get("Retry-After"))
	}
	if link.callCount() != 0 {
		t.Fatal("Link Service must not be called while blocked")
	}
	if got := lim.ops(); len(got) != 1 {
		t.Fatalf("limiter calls %v", got)
	}
	if resultOf(t, logs) != "rate_limited" {
		t.Fatalf("logs: %s", logs)
	}
}

func TestUnlockEmptyOrMissingPassword(t *testing.T) {
	for name, c := range map[string]unlockCase{
		"empty field":          {body: form("")},
		"no field":             {body: "other=1"},
		"password only in URL": {path: "/" + testCode + "/unlock?password=" + url.QueryEscape(testPassword), body: ""},
		"not a form":           {body: `{"password":"x"}`, setup: func(r *http.Request) { r.Header.Set("Content-Type", "application/json") }},
	} {
		t.Run(name, func(t *testing.T) {
			c.link = &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, OriginalURL: "https://x.test"}}
			c.limiter = &stubLimiter{}
			rr, logs := postUnlock(t, c)
			assertHTMLPage(t, rr, http.StatusUnauthorized, formHintEmpty)
			if c.link.callCount() != 0 || len(c.limiter.ops()) != 0 {
				t.Fatalf("no calls expected: link %d, limiter %v", c.link.callCount(), c.limiter.ops())
			}
			if resultOf(t, logs) != "form" {
				t.Fatalf("logs: %s", logs)
			}
		})
	}
}

func TestUnlockBodyTooLarge(t *testing.T) {
	link := &stubLink{}
	rr, logs := postUnlock(t, unlockCase{link: link, body: form(strings.Repeat("a", maxUnlockBody))})
	assertHTMLPage(t, rr, http.StatusRequestEntityTooLarge, "Некорректный запрос")
	if link.callCount() != 0 || resultOf(t, logs) != "bad_request" {
		t.Fatalf("calls %d, logs %s", link.callCount(), logs)
	}
}

func TestUnlockMalformedForm(t *testing.T) {
	rr, _ := postUnlock(t, unlockCase{body: "password=%zz"})
	assertHTMLPage(t, rr, http.StatusBadRequest, "Некорректный запрос")
}

func TestUnlockInvalidShortCode(t *testing.T) {
	link := &stubLink{}
	rr, _ := postUnlock(t, unlockCase{link: link, path: "/ab/unlock", body: form(testPassword)})
	assertHTMLPage(t, rr, http.StatusNotFound, "Ссылка не найдена")
	if link.callCount() != 0 {
		t.Fatal("Link Service must not be called")
	}
}

func TestUnlockOtherOutcomes(t *testing.T) {
	tests := []struct {
		name     string
		decision linkclient.Decision
		err      error
		status   int
		contains string
		result   string
	}{
		{"not found", linkclient.Decision{Outcome: linkclient.NotFound}, nil, http.StatusNotFound, "Ссылка не найдена", "not_found"},
		{"gone", linkclient.Decision{Outcome: linkclient.Gone, Reason: "link_expired"}, nil, http.StatusGone, "Ссылка недоступна", "gone"},
		{"password required", linkclient.Decision{Outcome: linkclient.PasswordRequired}, nil, http.StatusUnauthorized, formHintEmpty, "form"},
		{"link failure", linkclient.Decision{}, fmt.Errorf("%w: boom", linkclient.ErrUnavailable), http.StatusServiceUnavailable, "временно недоступен", "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lim := &stubLimiter{}
			rr, logs := postUnlock(t, unlockCase{link: &stubLink{decision: tt.decision, err: tt.err}, limiter: lim, body: form(testPassword)})
			assertHTMLPage(t, rr, tt.status, tt.contains)
			if resultOf(t, logs) != tt.result {
				t.Fatalf("logs: %s", logs)
			}
			for _, op := range lim.ops() {
				if strings.HasPrefix(op, "fail:") {
					t.Fatal("only a wrong password counts as a failed attempt")
				}
			}
		})
	}
}

func TestUnlockLimiterUnavailableFailsOpen(t *testing.T) {
	redisDown := errors.New("redis: connection refused")
	t.Run("wrong password", func(t *testing.T) {
		link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordInvalid}}
		lim := &stubLimiter{blockedErr: redisDown, failErr: redisDown}
		rr, logs := postUnlock(t, unlockCase{link: link, limiter: lim, body: form(testPassword)})
		assertHTMLPage(t, rr, http.StatusUnauthorized, formHintWrong)
		if link.callCount() != 1 {
			t.Fatal("Link Service must still be asked")
		}
		if strings.Count(logs, "unlock rate limiter unavailable") != 2 {
			t.Fatalf("expected two warnings: %s", logs)
		}
	})
	t.Run("correct password", func(t *testing.T) {
		link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, OriginalURL: "https://x.test"}}
		lim := &stubLimiter{blockedErr: redisDown, resetErr: redisDown}
		rr, _ := postUnlock(t, unlockCase{link: link, limiter: lim, body: form(testPassword)})
		if rr.Code != http.StatusFound {
			t.Fatalf("status %d", rr.Code)
		}
	})
}

func TestUnlockKeyUsesClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	viaProxy := func(r *http.Request) {
		r.RemoteAddr = "10.0.0.2:4000"
		r.Header.Set("X-Forwarded-For", "6.6.6.6, 198.51.100.9")
	}
	for name, tc := range map[string]struct {
		trusted []netip.Prefix
		wantIP  string
	}{
		"trusted proxy":   {trusted, "198.51.100.9"},
		"untrusted proxy": {nil, "10.0.0.2"},
	} {
		t.Run(name, func(t *testing.T) {
			lim := &stubLimiter{}
			postUnlock(t, unlockCase{
				link:    &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordInvalid}},
				limiter: lim, trusted: tc.trusted, body: form(testPassword), setup: viaProxy,
			})
			if want := "blocked:" + testCode + "|" + tc.wantIP; lim.ops()[0] != want {
				t.Fatalf("got %v, want %s", lim.ops(), want)
			}
		})
	}
}

func TestUnlockOnlyPost(t *testing.T) {
	link := &stubLink{}
	rr, _ := serve(t, link, http.MethodGet, "/"+testCode+"/unlock")
	if rr.Code != http.StatusNotFound || link.callCount() != 0 {
		t.Fatalf("status %d, calls %d", rr.Code, link.callCount())
	}
}

func TestNewHandlerRequiresDeps(t *testing.T) {
	for name, deps := range map[string]Deps{
		"no limiter": {Link: &stubLink{}, Events: &stubEvents{}},
		"no events":  {Link: &stubLink{}, Limiter: &stubLimiter{}},
		"no link":    {Limiter: &stubLimiter{}, Events: &stubEvents{}},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()
			NewHandler(slog.Default(), deps)
		})
	}
}

func TestUnlockPublishesVisitOnlyOnSuccess(t *testing.T) {
	ok := &stubEvents{}
	link := &stubLink{decision: linkclient.Decision{Outcome: linkclient.Allowed, LinkID: "link-1", OriginalURL: "https://x.test"}}
	if rr, _ := postUnlock(t, unlockCase{link: link, events: ok, body: form(testPassword)}); rr.Code != http.StatusFound {
		t.Fatalf("status %d", rr.Code)
	}
	if v := ok.published(); len(v) != 1 || v[0].LinkID != "link-1" {
		t.Fatalf("published %+v", v)
	}

	wrong := &stubEvents{}
	postUnlock(t, unlockCase{link: &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordInvalid}}, events: wrong, body: form(testPassword)})
	if v := wrong.published(); len(v) != 0 {
		t.Fatalf("wrong password must not publish, got %+v", v)
	}
}
