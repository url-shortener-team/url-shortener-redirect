package linkclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/config"
)

const (
	testToken  = "test-service-token"
	testLinkID = "2f6b7c1e-3d4a-4f5b-8c9d-0e1f2a3b4c5d"
)

type captured struct {
	method, path, auth, contentType, requestID string
	body                                       map[string]any
}

// fakeLink starts a Link Service stub that records the request and replies
// with the given status and body.
func fakeLink(t *testing.T, status int, body string) (*Client, *captured) {
	t.Helper()
	got := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.path = r.URL.EscapedPath()
		got.auth = r.Header.Get("Authorization")
		got.contentType = r.Header.Get("Content-Type")
		got.requestID = r.Header.Get("X-Request-ID")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &got.body); err != nil {
			t.Errorf("request body is not JSON: %q", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return newClient(srv.URL, time.Second), got
}

func newClient(baseURL string, timeout time.Duration) *Client {
	return New(config.LinkConfig{BaseURL: baseURL, Token: testToken, Timeout: timeout})
}

func TestAuthorizeSendsContractRequest(t *testing.T) {
	c, got := fakeLink(t, http.StatusOK, `{"link_id":"`+testLinkID+`","original_url":"https://example.com/a?b=1"}`)

	if _, err := c.Authorize(context.Background(), "Abc123", nil, "req-1"); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if got.method != http.MethodPost || got.path != "/internal/links/Abc123/authorize" {
		t.Fatalf("unexpected request line: %s %s", got.method, got.path)
	}
	if got.auth != "Bearer "+testToken {
		t.Fatalf("Authorization header %q", got.auth)
	}
	if got.contentType != "application/json" || got.requestID != "req-1" {
		t.Fatalf("headers: content-type %q, request id %q", got.contentType, got.requestID)
	}
	if len(got.body) != 0 {
		t.Fatalf("body without password must be {}, got %v", got.body)
	}
}

func TestAuthorizeSendsPassword(t *testing.T) {
	c, got := fakeLink(t, http.StatusOK, `{"link_id":"`+testLinkID+`","original_url":"https://example.com"}`)
	if _, err := c.Authorize(context.Background(), "Abc123", new("p@ss word"), ""); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if got.body["password"] != "p@ss word" || len(got.body) != 1 {
		t.Fatalf("body %v", got.body)
	}
	if got.requestID != "" {
		t.Fatalf("empty request id must not be sent, got %q", got.requestID)
	}
}

func TestAuthorizeDecisions(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   Decision
	}{
		{
			"allowed", http.StatusOK,
			`{"link_id":"` + testLinkID + `","original_url":"https://example.com/x"}`,
			Decision{Outcome: Allowed, LinkID: testLinkID, OriginalURL: "https://example.com/x"},
		},
		{"not found", http.StatusNotFound, `{"code":"link_not_found","message":"x"}`, Decision{Outcome: NotFound}},
		{"revoked", http.StatusGone, `{"code":"link_revoked"}`, Decision{Outcome: Gone, Reason: "link_revoked"}},
		{"expired", http.StatusGone, `{"code":"link_expired"}`, Decision{Outcome: Gone, Reason: "link_expired"}},
		{"limit", http.StatusGone, `{"code":"link_limit_reached"}`, Decision{Outcome: Gone, Reason: "link_limit_reached"}},
		{"gone with unknown code", http.StatusGone, `not json`, Decision{Outcome: Gone}},
		{"password required", http.StatusUnauthorized, `{"code":"password_required"}`, Decision{Outcome: PasswordRequired}},
		{"password invalid", http.StatusUnauthorized, `{"code":"password_invalid"}`, Decision{Outcome: PasswordInvalid}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := fakeLink(t, tt.status, tt.body)
			got, err := c.Authorize(context.Background(), "Abc123", nil, "")
			if err != nil {
				t.Fatalf("Authorize: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestAuthorizeFailures(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"bad service token", http.StatusUnauthorized, `{"code":"unauthorized"}`, ErrUnauthorized},
		{"401 without code", http.StatusUnauthorized, ``, ErrUnauthorized},
		{"404 from wrong base URL", http.StatusNotFound, `{"detail":"Not Found"}`, ErrUnavailable},
		{"validation error", http.StatusUnprocessableEntity, `{"code":"validation_error"}`, ErrUnavailable},
		{"server error", http.StatusInternalServerError, `{"code":"internal_error"}`, ErrUnavailable},
		{"unavailable", http.StatusServiceUnavailable, ``, ErrUnavailable},
		{"authorize unavailable", http.StatusServiceUnavailable, `{"code":"authorize_unavailable","message":"x"}`, ErrUnavailable},
		{"redirect is not followed", http.StatusFound, ``, ErrUnavailable},
		{"200 not json", http.StatusOK, `<html>`, ErrUnavailable},
		{"200 bad link id", http.StatusOK, `{"link_id":"42","original_url":"https://example.com"}`, ErrUnavailable},
		{"200 javascript url", http.StatusOK, `{"link_id":"` + testLinkID + `","original_url":"javascript:alert(1)"}`, ErrUnavailable},
		{"200 data url", http.StatusOK, `{"link_id":"` + testLinkID + `","original_url":"data:text/html,x"}`, ErrUnavailable},
		{"200 relative url", http.StatusOK, `{"link_id":"` + testLinkID + `","original_url":"/local"}`, ErrUnavailable},
		{"200 missing url", http.StatusOK, `{"link_id":"` + testLinkID + `"}`, ErrUnavailable},
		{"200 oversized", http.StatusOK, `{"link_id":"` + testLinkID + `","original_url":"https://e.com/` + strings.Repeat("a", maxResponseBytes) + `"}`, ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := fakeLink(t, tt.status, tt.body)
			got, err := c.Authorize(context.Background(), "Abc123", nil, "")
			if !errors.Is(err, tt.want) {
				t.Fatalf("got error %v, want %v", err, tt.want)
			}
			if got != (Decision{}) {
				t.Fatalf("decision must be empty on error, got %+v", got)
			}
		})
	}
}

func TestAuthorizeTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	c := newClient(srv.URL, 50*time.Millisecond)
	start := time.Now()
	_, err := c.Authorize(context.Background(), "Abc123", nil, "")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v, want ErrUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout not applied, took %v", elapsed)
	}
}

func TestAuthorizeErrorsDoNotLeakSecrets(t *testing.T) {
	// Closed port: connection refused. The error must not contain the URL
	// (with the short code), the token or the password.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	c := newClient("http://"+addr, time.Second)
	_, err = c.Authorize(context.Background(), "SecretCode", new("hunter2"), "")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v, want ErrUnavailable", err)
	}
	for _, s := range []string{"SecretCode", testToken, "hunter2"} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("error leaks %q: %v", s, err)
		}
	}
}

func TestOutcomeString(t *testing.T) {
	for o, want := range map[Outcome]string{
		Allowed: "allowed", NotFound: "not_found", Gone: "gone",
		PasswordRequired: "password_required", PasswordInvalid: "password_invalid", Outcome(99): "outcome(99)",
	} {
		if o.String() != want {
			t.Errorf("%d: got %q, want %q", int(o), o.String(), want)
		}
	}
}
