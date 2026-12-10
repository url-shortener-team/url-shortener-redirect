package httpapi

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/events"
	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/logging"
	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
)

var allowed = linkclient.Decision{Outcome: linkclient.Allowed, LinkID: "link-1", OriginalURL: "https://x.test"}

// scrapeMetrics serves one request through h and returns /_/metrics.
func scrapeMetrics(t *testing.T, h http.Handler, req *http.Request) string {
	t.Helper()
	h.ServeHTTP(httptest.NewRecorder(), req)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, MetricsPath, nil))
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("metrics: status %d, content type %q", rr.Code, rr.Header().Get("Content-Type"))
	}
	b, _ := io.ReadAll(rr.Body)
	return string(b)
}

func metricsHandler(deps Deps) http.Handler {
	if deps.Limiter == nil {
		deps.Limiter = &stubLimiter{}
	}
	if deps.Events == nil {
		deps.Events = &stubEvents{}
	}
	deps.Metrics = metrics.New()
	return NewHandler(logging.New(io.Discard, slog.LevelInfo), deps)
}

func assertMetrics(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %s", w)
		}
	}
	if t.Failed() {
		t.Logf("metrics:\n%s", out)
	}
}

func TestMetricsRedirect(t *testing.T) {
	h := metricsHandler(Deps{Link: &stubLink{decision: allowed}})
	out := scrapeMetrics(t, h, httptest.NewRequest(http.MethodGet, "/Abc123", nil))
	assertMetrics(t, out,
		`redirect_http_requests_total{code="302",result="redirect",route="GET /{code}"} 1`,
		`redirect_http_request_duration_seconds_count{route="GET /{code}"} 1`,
		`redirect_link_authorize_total{outcome="allowed"} 1`,
		`redirect_link_authorize_duration_seconds_count 1`,
		`redirect_visit_events_total{outcome="published"} 1`,
	)
	if strings.Contains(out, "redirect_dependency_errors_total{") {
		t.Errorf("no dependency errors expected:\n%s", out)
	}
	if strings.Contains(out, "Abc123") {
		t.Error("short code must not appear in labels")
	}
}

func TestMetricsRedirectLatencyExcludesPublish(t *testing.T) {
	ev := &stubEvents{onPublish: func() { time.Sleep(300 * time.Millisecond) }}
	h := metricsHandler(Deps{Link: &stubLink{decision: allowed}, Events: ev})
	out := scrapeMetrics(t, h, httptest.NewRequest(http.MethodGet, "/Abc123", nil))
	// The visitor got the 302 before the slow publish started.
	assertMetrics(t, out, `redirect_http_request_duration_seconds_bucket{route="GET /{code}",le="0.1"} 1`)
}

func TestMetricsLostEvents(t *testing.T) {
	for _, c := range []struct {
		err     error
		outcome string
	}{
		{events.ErrNotConnected, "not_connected"},
		{fmt.Errorf("%w: nack", events.ErrNotConfirmed), "not_confirmed"},
		{events.ErrBlocked, "blocked"},
		{events.ErrBusy, "busy"},
		{errors.New("boom"), "error"},
	} {
		t.Run(c.outcome, func(t *testing.T) {
			h := metricsHandler(Deps{Link: &stubLink{decision: allowed}, Events: &stubEvents{err: c.err}})
			out := scrapeMetrics(t, h, httptest.NewRequest(http.MethodGet, "/Abc123", nil))
			assertMetrics(t, out,
				`redirect_visit_events_total{outcome="`+c.outcome+`"} 1`,
				`redirect_dependency_errors_total{dependency="rabbitmq"} 1`,
				`redirect_http_requests_total{code="302",result="redirect",route="GET /{code}"} 1`,
			)
		})
	}
}

func TestMetricsLinkFailures(t *testing.T) {
	for _, c := range []struct {
		err     error
		outcome string
	}{
		{linkclient.ErrUnavailable, "unavailable"},
		{linkclient.ErrUnauthorized, "unauthorized"},
	} {
		t.Run(c.outcome, func(t *testing.T) {
			h := metricsHandler(Deps{Link: &stubLink{err: c.err}})
			out := scrapeMetrics(t, h, httptest.NewRequest(http.MethodGet, "/Abc123", nil))
			assertMetrics(t, out,
				`redirect_link_authorize_total{outcome="`+c.outcome+`"} 1`,
				`redirect_dependency_errors_total{dependency="link"} 1`,
				`redirect_http_requests_total{code="503",result="error",route="GET /{code}"} 1`,
			)
		})
	}
}

func TestMetricsRedisFailure(t *testing.T) {
	limiter := &stubLimiter{blockedErr: errors.New("redis down")}
	h := metricsHandler(Deps{Link: &stubLink{decision: linkclient.Decision{Outcome: linkclient.PasswordInvalid}}, Limiter: limiter})
	req := httptest.NewRequest(http.MethodPost, "/Abc123/unlock", strings.NewReader(form(testPassword)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	out := scrapeMetrics(t, h, req)
	assertMetrics(t, out,
		`redirect_dependency_errors_total{dependency="redis"} 1`,
		`redirect_link_authorize_total{outcome="password_invalid"} 1`,
		`redirect_http_requests_total{code="401",result="password_invalid",route="POST /{code}/unlock"} 1`,
	)
}

func TestMetricsUnknownPathUsesPattern(t *testing.T) {
	h := metricsHandler(Deps{Link: &stubLink{}})
	out := scrapeMetrics(t, h, httptest.NewRequest(http.MethodGet, "/some/secret/path", nil))
	assertMetrics(t, out, `redirect_http_requests_total{code="404",result="not_found",route="/"} 1`)
	if strings.Contains(out, "secret") {
		t.Error("raw path must not appear in labels")
	}
}
