package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rr := httptest.NewRecorder()
	m.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d", rr.Code)
	}
	b, _ := io.ReadAll(rr.Body)
	return string(b)
}

func TestMetricsExposed(t *testing.T) {
	m := New()
	m.ObserveRequest("GET /{code}", 302, "redirect", 40*time.Millisecond)
	m.ObserveLinkCall("allowed", 30*time.Millisecond)
	m.DependencyError(DependencyRedis)
	m.VisitEvent("published")
	m.VisitEventUnroutable()
	up := true
	m.TrackUp(DependencyRabbitMQ, func() bool { return up })
	m.SetBuildInfo("1.2.3", "abc123")

	out := scrape(t, m)
	for _, want := range []string{
		`redirect_http_requests_total{code="302",result="redirect",route="GET /{code}"} 1`,
		`redirect_http_request_duration_seconds_bucket{route="GET /{code}",le="0.05"} 1`,
		`redirect_link_authorize_total{outcome="allowed"} 1`,
		`redirect_link_authorize_duration_seconds_count 1`,
		`redirect_dependency_errors_total{dependency="redis"} 1`,
		`redirect_visit_events_total{outcome="published"} 1`,
		`redirect_visit_events_unroutable_total 1`,
		`redirect_dependency_up{dependency="rabbitmq"} 1`,
		`redirect_build_info{revision="abc123",version="1.2.3"} 1`,
		`go_goroutines`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}

	up = false
	if !strings.Contains(scrape(t, m), `redirect_dependency_up{dependency="rabbitmq"} 0`) {
		t.Error("up gauge must follow the function")
	}
}

func TestMetricsAreIndependent(t *testing.T) {
	a, b := New(), New()
	a.VisitEvent("published")
	if got := testutil.ToFloat64(b.visitEvents.WithLabelValues("published")); got != 0 {
		t.Fatalf("registries share state: %v", got)
	}
}
