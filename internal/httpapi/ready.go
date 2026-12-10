package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// ReadyPath is the readiness endpoint.
const ReadyPath = ServicePrefix + "ready"

// CodeServiceUnavailable is the error code of a failed readiness check.
const CodeServiceUnavailable = "service_unavailable"

// Check states in ReadyResponse.
const (
	CheckOK          = "ok"
	CheckUnavailable = "unavailable"
)

// readyTimeout bounds all checks of one readiness request.
const readyTimeout = 2 * time.Second

// ReadinessCheck reports whether a dependency is usable; nil means ready.
type ReadinessCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// ReadyResponse is the body of the readiness endpoint. Checks maps every
// dependency to CheckOK or CheckUnavailable; error details go to the log only.
type ReadyResponse struct {
	Status  string            `json:"status,omitempty"`
	Code    string            `json:"code,omitempty"`
	Message string            `json:"message,omitempty"`
	Checks  map[string]string `json:"checks"`
}

// readyHandler answers 200 when every check passes and 503 otherwise.
// Redirects keep working while Redis or RabbitMQ is down (fail open), so
// readiness is a signal for monitoring, not a reason to restart; Link Service
// is not checked, so its failure does not cascade (docs/design.md).
func readyHandler(logger *slog.Logger, checks []ReadinessCheck) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()

		results := make([]error, len(checks))
		var wg sync.WaitGroup
		for i, c := range checks {
			wg.Go(func() { results[i] = c.Check(ctx) })
		}
		wg.Wait()

		resp := ReadyResponse{Checks: make(map[string]string, len(checks))}
		ready := true
		for i, c := range checks {
			if err := results[i]; err != nil {
				ready = false
				resp.Checks[c.Name] = CheckUnavailable
				logger.WarnContext(ctx, "readiness check failed",
					slog.String("request_id", RequestIDFromContext(ctx)),
					slog.String("check", c.Name),
					slog.String("error", err.Error()))
				continue
			}
			resp.Checks[c.Name] = CheckOK
		}

		if !ready {
			resp.Code, resp.Message = CodeServiceUnavailable, "Dependencies are unavailable."
			writeJSON(w, http.StatusServiceUnavailable, resp)
			return
		}
		resp.Status = "ok"
		writeJSON(w, http.StatusOK, resp)
	}
}
