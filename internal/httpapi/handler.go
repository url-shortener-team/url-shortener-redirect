// Package httpapi contains the HTTP layer of the service: routing,
// middleware, handlers and server lifecycle.
package httpapi

import (
	"log/slog"
	"net/http"
)

// HealthPath is the liveness endpoint. Service endpoints live under "/_/"
// because "_" is not allowed in short codes, so they never collide.
const HealthPath = "/_/health"

// HealthResponse is the body of a successful health check.
type HealthResponse struct {
	Status string `json:"status"`
}

// NewHandler builds the root HTTP handler with all routes and middleware.
// link decides on transitions (Link Service client).
func NewHandler(logger *slog.Logger, link Authorizer) http.Handler {
	rh := &redirectHandler{logger: logger, link: link}

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, handleHealth)
	mux.HandleFunc("GET /{code}", rh.get)
	mux.HandleFunc("HEAD /{code}", rh.head)
	mux.HandleFunc("/", handleNotFound)

	var h http.Handler = mux
	h = withRecover(logger, h)
	h = withAccessLog(logger, h)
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
