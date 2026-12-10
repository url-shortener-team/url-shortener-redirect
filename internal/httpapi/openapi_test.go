package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"

	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/logging"
)

const openAPIPath = "../../docs/openapi.yaml"

// panickingLink simulates a bug behind a public path.
type panickingLink struct{}

func (panickingLink) Authorize(context.Context, string, *string, string) (linkclient.Decision, error) {
	panic("boom")
}

type openAPICase struct {
	name     string
	method   string
	path     string
	body     string // form body for POST
	deps     Deps
	status   int
	badInput bool // the request itself violates the spec (e.g. invalid short code)
}

func init() {
	// Public pages are HTML; validate them as plain strings.
	openapi3filter.RegisterBodyDecoder("text/html", openapi3filter.PlainBodyDecoder)
}

func loadOpenAPI(t *testing.T) (*openapi3.T, routers.Router) {
	t.Helper()
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromFile(openAPIPath)
	if err != nil {
		t.Fatalf("load %s: %v", openAPIPath, err)
	}
	if err := doc.Validate(loader.Context); err != nil {
		t.Fatalf("openapi.yaml is invalid: %v", err)
	}
	router, err := legacy.NewRouter(doc)
	if err != nil {
		t.Fatalf("router: %v", err)
	}
	return doc, router
}

func TestOpenAPIValid(t *testing.T) {
	loadOpenAPI(t)
}

// TestOpenAPIMatchesBehavior sends real requests to the handler, validates
// each request and response against docs/openapi.yaml and checks that every
// documented response is produced by some case.
func TestOpenAPIMatchesBehavior(t *testing.T) {
	doc, router := loadOpenAPI(t)

	link := func(d linkclient.Decision) Deps { return Deps{Link: &stubLink{decision: d}} }
	cases := []openAPICase{
		{name: "visit redirect", method: http.MethodGet, path: "/Abc123", deps: link(allowed), status: 302},
		{name: "visit form", method: http.MethodGet, path: "/Abc123", deps: link(linkclient.Decision{Outcome: linkclient.PasswordRequired}), status: 200},
		{name: "visit not found", method: http.MethodGet, path: "/Abc123", deps: link(linkclient.Decision{Outcome: linkclient.NotFound}), status: 404},
		{name: "visit invalid code", method: http.MethodGet, path: "/ab", deps: link(allowed), status: 404, badInput: true},
		{name: "visit gone", method: http.MethodGet, path: "/Abc123", deps: link(linkclient.Decision{Outcome: linkclient.Gone, Reason: "link_expired"}), status: 410},
		{name: "visit link down", method: http.MethodGet, path: "/Abc123", deps: Deps{Link: &stubLink{err: linkclient.ErrUnavailable}}, status: 503},
		{name: "visit panic", method: http.MethodGet, path: "/Abc123", deps: Deps{Link: panickingLink{}}, status: 500},
		{name: "visit head", method: http.MethodHead, path: "/Abc123", deps: link(allowed), status: 405},

		{name: "unlock redirect", method: http.MethodPost, path: "/Abc123/unlock", body: form(testPassword), deps: link(allowed), status: 302},
		{name: "unlock wrong", method: http.MethodPost, path: "/Abc123/unlock", body: form("nope"), deps: link(linkclient.Decision{Outcome: linkclient.PasswordInvalid}), status: 401},
		{name: "unlock empty", method: http.MethodPost, path: "/Abc123/unlock", body: form(""), deps: link(allowed), status: 401},
		{name: "unlock bad form", method: http.MethodPost, path: "/Abc123/unlock", body: "password=%zz", deps: link(allowed), status: 400, badInput: true},
		{name: "unlock too large", method: http.MethodPost, path: "/Abc123/unlock", body: form(strings.Repeat("x", maxUnlockBody)), deps: link(allowed), status: 413},
		{name: "unlock blocked", method: http.MethodPost, path: "/Abc123/unlock", body: form(testPassword), deps: Deps{Link: &stubLink{decision: allowed}, Limiter: &stubLimiter{blocked: 90_000_000_000}}, status: 429},
		{name: "unlock not found", method: http.MethodPost, path: "/Abc123/unlock", body: form(testPassword), deps: link(linkclient.Decision{Outcome: linkclient.NotFound}), status: 404},
		{name: "unlock gone", method: http.MethodPost, path: "/Abc123/unlock", body: form(testPassword), deps: link(linkclient.Decision{Outcome: linkclient.Gone}), status: 410},
		{name: "unlock link down", method: http.MethodPost, path: "/Abc123/unlock", body: form(testPassword), deps: Deps{Link: &stubLink{err: linkclient.ErrUnavailable}}, status: 503},
		{name: "unlock panic", method: http.MethodPost, path: "/Abc123/unlock", body: form(testPassword), deps: Deps{Link: panickingLink{}}, status: 500},

		{name: "health", method: http.MethodGet, path: HealthPath, deps: link(allowed), status: 200},
		{name: "ready ok", method: http.MethodGet, path: ReadyPath, deps: Deps{Link: &stubLink{}, Readiness: []ReadinessCheck{{"redis", ok}, {"rabbitmq", ok}}}, status: 200},
		{name: "ready down", method: http.MethodGet, path: ReadyPath, deps: Deps{Link: &stubLink{}, Readiness: []ReadinessCheck{{"redis", ok}, {"rabbitmq", func(context.Context) error { return errors.New("down") }}}}, status: 503},
		{name: "metrics", method: http.MethodGet, path: MetricsPath, deps: link(allowed), status: 200},
	}

	covered := map[string]bool{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.deps.Limiter == nil {
				c.deps.Limiter = &stubLimiter{}
			}
			if c.deps.Events == nil {
				c.deps.Events = &stubEvents{}
			}
			h := NewHandler(logging.New(io.Discard, slog.LevelError), c.deps)

			newReq := func() *http.Request {
				var body io.Reader
				if c.body != "" {
					body = strings.NewReader(c.body)
				}
				r := httptest.NewRequest(c.method, "http://localhost:8080"+c.path, body)
				if c.body != "" {
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				}
				return r
			}

			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, newReq())
			if rr.Code != c.status {
				t.Fatalf("status %d, want %d", rr.Code, c.status)
			}

			req := newReq()
			route, params, err := router.FindRoute(req)
			if err != nil {
				t.Fatalf("route not documented: %v", err)
			}
			in := &openapi3filter.RequestValidationInput{
				Request: req, PathParams: params, Route: route,
				Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
			}
			if err := openapi3filter.ValidateRequest(context.Background(), in); (err != nil) != c.badInput {
				t.Fatalf("request validation: err=%v, badInput=%v", err, c.badInput)
			}
			in.Options.SkipSettingDefaults = true
			out := &openapi3filter.ResponseValidationInput{
				RequestValidationInput: in,
				Status:                 rr.Code,
				Header:                 rr.Header(),
				Body:                   io.NopCloser(bytes.NewReader(rr.Body.Bytes())),
				Options:                &openapi3filter.Options{IncludeResponseStatus: true},
			}
			if err := openapi3filter.ValidateResponse(context.Background(), out); err != nil {
				t.Fatalf("response does not match openapi.yaml: %v", err)
			}
			covered[fmt.Sprintf("%s %s %d", c.method, route.Path, c.status)] = true
		})
	}

	// Every documented response must be produced by the handler, except
	// 500 on service paths, which only a bug can cause.
	var missing []string
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			for code := range op.Responses.Map() {
				status, _ := strconv.Atoi(code)
				key := fmt.Sprintf("%s %s %d", method, path, status)
				if status == 500 && strings.HasPrefix(path, ServicePrefix) {
					continue
				}
				if !covered[key] {
					missing = append(missing, key)
				}
			}
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Fatalf("documented but not exercised: %v", missing)
	}
}
