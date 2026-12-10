// Package httpapi contains the HTTP layer of the service: routing,
// middleware, handlers and server lifecycle.
package httpapi

import (
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
)

// ServicePrefix starts the paths of service endpoints. "_" is not allowed
// in short codes, so service paths never collide with links.
const ServicePrefix = "/_/"

// HealthPath is the liveness endpoint.
const HealthPath = ServicePrefix + "health"

// MetricsPath serves Prometheus metrics.
const MetricsPath = ServicePrefix + "metrics"

// HealthResponse is the body of a successful health check.
type HealthResponse struct {
	Status string `json:"status"`
}

// Deps are the dependencies of the HTTP layer.
type Deps struct {
	// Link decides on transitions (Link Service client). Required.
	Link Authorizer
	// Limiter limits wrong password attempts. Required.
	Limiter UnlockLimiter
	// Events publishes successful visits. Required.
	Events VisitPublisher
	// Metrics records request and dependency metrics and serves /_/metrics.
	// Optional: a private registry is created when nil.
	Metrics *metrics.Metrics
	// Readiness lists the dependencies checked by /_/ready.
	Readiness []ReadinessCheck
	// TrustedProxies may set X-Forwarded-For.
	TrustedProxies []netip.Prefix
}

// NewHandler builds the root HTTP handler with all routes and middleware.
// It panics if a required dependency is missing.
func NewHandler(logger *slog.Logger, deps Deps) http.Handler {
	if deps.Link == nil || deps.Limiter == nil || deps.Events == nil {
		panic("httpapi.NewHandler: Link, Limiter and Events are required")
	}
	m := deps.Metrics
	if m == nil {
		m = metrics.New()
	}
	rh := &redirectHandler{
		logger:  logger,
		metrics: m,
		link:    instrumentLink(deps.Link, m),
		limiter: deps.Limiter,
		events:  deps.Events,
		trusted: deps.TrustedProxies,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, handleHealth)
	mux.HandleFunc("GET "+ReadyPath, readyHandler(logger, deps.Readiness))
	mux.Handle("GET "+MetricsPath, m.Handler())
	mux.HandleFunc("GET /{code}", rh.get)
	mux.HandleFunc("HEAD /{code}", rh.head)
	mux.HandleFunc("POST /{code}/unlock", rh.unlock)
	mux.HandleFunc("/", handleNotFound)

	var h http.Handler = mux
	h = withRecover(logger, h)
	h = withAccessLog(logger, m, h)
	h = withRequestID(h)
	return h
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, HealthResponse{Status: "ok"})
}

// handleNotFound answers every unknown path with the public 404 page.
func handleNotFound(w http.ResponseWriter, r *http.Request) {
	setResult(r, resultNotFound)
	renderMessage(w, http.StatusNotFound, pageNotFound)
}
