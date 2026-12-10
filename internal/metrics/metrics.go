// Package metrics defines the Prometheus metrics of Redirect Service.
// Every metric has the redirect_ prefix; labels have small fixed value sets
// (routes are mux patterns, never raw paths or short codes).
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Dependencies for DependencyError.
const (
	DependencyLink     = "link"
	DependencyRedis    = "redis"
	DependencyRabbitMQ = "rabbitmq"
)

// latencyBuckets are in seconds; they are dense around the 300 ms p95 target
// of spec 11.1.
var latencyBuckets = []float64{.005, .01, .025, .05, .1, .15, .2, .3, .5, 1, 2.5, 5}

// Metrics holds the collectors and their registry. It is safe for
// concurrent use.
type Metrics struct {
	registry *prometheus.Registry

	requests        *prometheus.CounterVec
	requestDuration *prometheus.HistogramVec
	linkCalls       *prometheus.CounterVec
	linkDuration    prometheus.Histogram
	depErrors       *prometheus.CounterVec
	visitEvents     *prometheus.CounterVec
	unroutable      prometheus.Counter
}

// New creates the metrics in their own registry, together with the Go
// runtime and process collectors.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "redirect_http_requests_total",
			Help: "HTTP requests by route, status code and result.",
		}, []string{"route", "code", "result"}),
		requestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "redirect_http_request_duration_seconds",
			Help:    "HTTP request latency by route, until the response is complete.",
			Buckets: latencyBuckets,
		}, []string{"route"}),
		linkCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "redirect_link_authorize_total",
			Help: "Link Service authorize calls by outcome.",
		}, []string{"outcome"}),
		linkDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "redirect_link_authorize_duration_seconds",
			Help:    "Latency of Link Service authorize calls.",
			Buckets: latencyBuckets,
		}),
		depErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "redirect_dependency_errors_total",
			Help: "Failed calls to dependencies (link, redis, rabbitmq).",
		}, []string{"dependency"}),
		visitEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "redirect_visit_events_total",
			Help: "Visit events by outcome: published or the reason they were lost.",
		}, []string{"outcome"}),
		unroutable: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "redirect_visit_events_unroutable_total",
			Help: "Visit events returned by the broker because no queue is bound.",
		}),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.requests, m.requestDuration, m.linkCalls, m.linkDuration,
		m.depErrors, m.visitEvents, m.unroutable,
	)
	return m
}

// Handler serves the metrics in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Registry is exposed for tests and extra collectors.
func (m *Metrics) Registry() *prometheus.Registry { return m.registry }

// ObserveRequest records one finished HTTP request.
func (m *Metrics) ObserveRequest(route string, status int, result string, d time.Duration) {
	m.requests.WithLabelValues(route, strconv.Itoa(status), result).Inc()
	m.requestDuration.WithLabelValues(route).Observe(d.Seconds())
}

// ObserveLinkCall records one authorize call.
func (m *Metrics) ObserveLinkCall(outcome string, d time.Duration) {
	m.linkCalls.WithLabelValues(outcome).Inc()
	m.linkDuration.Observe(d.Seconds())
}

// DependencyError counts a failed call to a dependency.
func (m *Metrics) DependencyError(dependency string) {
	m.depErrors.WithLabelValues(dependency).Inc()
}

// VisitEvent counts a visit event by outcome ("published" or a loss reason).
func (m *Metrics) VisitEvent(outcome string) {
	m.visitEvents.WithLabelValues(outcome).Inc()
}

// VisitEventUnroutable counts an event the broker returned as unroutable.
func (m *Metrics) VisitEventUnroutable() { m.unroutable.Inc() }

// SetBuildInfo registers redirect_build_info{version,revision} = 1.
func (m *Metrics) SetBuildInfo(version, revision string) {
	m.registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name:        "redirect_build_info",
		Help:        "Version and Git revision of the running build; always 1.",
		ConstLabels: prometheus.Labels{"version": version, "revision": revision},
	}, func() float64 { return 1 }))
}

// TrackUp registers a gauge redirect_dependency_up{dependency} that is 1
// while up() returns true. It is evaluated on every scrape.
func (m *Metrics) TrackUp(dependency string, up func() bool) {
	m.registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name:        "redirect_dependency_up",
		Help:        "1 if the dependency is usable right now, 0 otherwise.",
		ConstLabels: prometheus.Labels{"dependency": dependency},
	}, func() float64 {
		if up() {
			return 1
		}
		return 0
	}))
}
