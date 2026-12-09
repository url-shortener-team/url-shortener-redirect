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
func NewHandler(logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, handleHealth)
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

func handleNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, CodeNotFound, "The requested resource was not found.")
}
