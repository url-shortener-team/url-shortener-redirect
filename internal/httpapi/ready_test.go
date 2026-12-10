package httpapi

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/logging"
)

func serveReady(t *testing.T, checks ...ReadinessCheck) (*httptest.ResponseRecorder, []map[string]any) {
	t.Helper()
	var logs bytes.Buffer
	deps := testDeps(&stubLink{})
	deps.Readiness = checks
	h := NewHandler(logging.New(&logs, slog.LevelDebug), deps)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, ReadyPath, nil))
	return rr, logRecords(t, &logs)
}

func ok(context.Context) error { return nil }

func TestReadyAllOK(t *testing.T) {
	rr, recs := serveReady(t, ReadinessCheck{"redis", ok}, ReadinessCheck{"rabbitmq", ok})
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d", rr.Code)
	}
	got := decode[ReadyResponse](t, rr.Body)
	if got.Status != "ok" || got.Code != "" || got.Checks["redis"] != CheckOK || got.Checks["rabbitmq"] != CheckOK {
		t.Fatalf("body %+v", got)
	}
	if len(recs) != 1 || recs[0]["level"] != "DEBUG" {
		t.Fatalf("ready probe must log at debug: %v", recs)
	}
}

func TestReadyDependencyDown(t *testing.T) {
	down := func(context.Context) error { return errors.New("dial tcp 10.0.0.5:5672: connection refused") }
	rr, recs := serveReady(t, ReadinessCheck{"redis", ok}, ReadinessCheck{"rabbitmq", down})
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "10.0.0.5") {
		t.Fatalf("error details leaked: %s", rr.Body.String())
	}
	got := decode[ReadyResponse](t, rr.Body)
	if got.Code != CodeServiceUnavailable || got.Message == "" || got.Status != "" ||
		got.Checks["redis"] != CheckOK || got.Checks["rabbitmq"] != CheckUnavailable {
		t.Fatalf("body %+v", got)
	}
	var checkLogged, accessWarn bool
	for _, r := range recs {
		if r["msg"] == "readiness check failed" && r["check"] == "rabbitmq" && strings.Contains(r["error"].(string), "refused") {
			checkLogged = true
		}
		if r["route"] == "GET "+ReadyPath && r["level"] == "WARN" {
			accessWarn = true
		}
	}
	if !checkLogged || !accessWarn {
		t.Fatalf("logs: %v", recs)
	}
}

func TestReadyChecksAreBounded(t *testing.T) {
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	start := time.Now()
	rr, _ := serveReady(t, ReadinessCheck{"redis", hang}, ReadinessCheck{"rabbitmq", hang})
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rr.Code)
	}
	// Checks run concurrently under one timeout.
	if d := time.Since(start); d > readyTimeout+time.Second {
		t.Fatalf("took %v", d)
	}
}
