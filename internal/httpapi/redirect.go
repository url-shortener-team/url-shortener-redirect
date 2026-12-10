package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/events"
	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
)

// VisitPublisher sends visit events to Link Service. It is implemented by
// events.Publisher; see docs/contracts/visit-event.md.
type VisitPublisher interface {
	Publish(ctx context.Context, v events.Visit) (eventID string, err error)
}

// Authorizer decides whether a transition is allowed. It is implemented by
// linkclient.Client; see docs/contracts/link-authorize.md.
type Authorizer interface {
	Authorize(ctx context.Context, shortCode string, password *string, requestID string) (linkclient.Decision, error)
}

// Values of the "result" field in the access log.
const (
	resultRedirect         = "redirect"
	resultForm             = "form"
	resultNotFound         = "not_found"
	resultGone             = "gone"
	resultError            = "error"
	resultMethodNotAllowed = "method_not_allowed"
	resultPasswordInvalid  = "password_invalid"
	resultRateLimited      = "rate_limited"
	resultBadRequest       = "bad_request"
)

type redirectHandler struct {
	logger  *slog.Logger
	link    Authorizer
	metrics *metrics.Metrics
	limiter UnlockLimiter
	events  VisitPublisher
	trusted []netip.Prefix
}

// validShortCode reports whether s matches [A-Za-z0-9]{3,32} (spec 4.4).
func validShortCode(s string) bool {
	if len(s) < 3 || len(s) > 32 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// get handles GET /{short_code}: redirect, password form, 404 or 410.
func (h *redirectHandler) get(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !validShortCode(code) {
		setResult(r, resultNotFound)
		renderMessage(w, http.StatusNotFound, pageNotFound)
		return
	}

	d, err := h.link.Authorize(r.Context(), code, nil, RequestIDFromContext(r.Context()))
	if err != nil {
		h.linkFailure(w, r, err)
		return
	}

	switch d.Outcome {
	case linkclient.Allowed:
		h.allow(w, r, d)
	case linkclient.PasswordRequired:
		setResult(r, resultForm)
		renderPasswordForm(w, http.StatusOK, code, "")
	case linkclient.PasswordInvalid:
		// Not expected without a password; show the form, never redirect.
		h.logger.WarnContext(r.Context(), "link service returned password_invalid without password",
			slog.String("request_id", RequestIDFromContext(r.Context())))
		setResult(r, resultForm)
		renderPasswordForm(w, http.StatusOK, code, "")
	default:
		h.respondUnavailableLink(w, r, d)
	}
}

// respondUnavailableLink answers outcomes shared by GET and unlock:
// not found, gone, or an unexpected outcome.
func (h *redirectHandler) respondUnavailableLink(w http.ResponseWriter, r *http.Request, d linkclient.Decision) {
	switch d.Outcome {
	case linkclient.NotFound:
		setResult(r, resultNotFound)
		renderMessage(w, http.StatusNotFound, pageNotFound)
	case linkclient.Gone:
		setResult(r, resultGone)
		renderMessage(w, http.StatusGone, pageGone)
	default:
		h.linkFailure(w, r, errors.New("unexpected authorize outcome: "+d.Outcome.String()))
	}
}

// head rejects HEAD /{short_code}: answering it would require authorize,
// which counts a use, while HEAD must be safe.
func (h *redirectHandler) head(w http.ResponseWriter, r *http.Request) {
	setResult(r, resultMethodNotAllowed)
	setPublicHeaders(w.Header())
	w.Header().Set("Allow", http.MethodGet)
	w.WriteHeader(http.StatusMethodNotAllowed)
}

// linkFailure answers 503 when Link Service cannot give a decision.
func (h *redirectHandler) linkFailure(w http.ResponseWriter, r *http.Request, err error) {
	setResult(r, resultError)
	level, msg := slog.LevelError, "link service authorize failed"
	switch {
	case r.Context().Err() != nil:
		// The visitor went away; not a dependency failure.
		level, msg = slog.LevelWarn, "client closed request during authorize"
	case errors.Is(err, linkclient.ErrUnauthorized):
		msg = "link service rejected the service token: check INTERNAL_SERVICE_TOKEN"
	}
	h.logger.LogAttrs(r.Context(), level, msg,
		slog.String("request_id", RequestIDFromContext(r.Context())),
		slog.String("error", err.Error()),
	)
	renderMessage(w, http.StatusServiceUnavailable, pageUnavailable)
}

// allow completes an allowed transition: 302 to the original URL, then the
// visit event. The response is flushed before publishing, so the visitor is
// never delayed by the broker (spec 7.2).
func (h *redirectHandler) allow(w http.ResponseWriter, r *http.Request, d linkclient.Decision) {
	visitedAt := time.Now()
	setResult(r, resultRedirect)
	redirect(w, d.OriginalURL)
	_ = http.NewResponseController(w).Flush() // best effort; the 302 is complete anyway

	// The client may disconnect after the redirect; the event must still go out.
	ctx := context.WithoutCancel(r.Context())
	requestID := RequestIDFromContext(ctx)
	eventID, err := h.events.Publish(ctx, events.Visit{LinkID: d.LinkID, VisitedAt: visitedAt, RequestID: requestID})
	h.metrics.VisitEvent(eventOutcome(err))
	if err != nil {
		h.metrics.DependencyError(metrics.DependencyRabbitMQ)
		h.logger.WarnContext(ctx, "visit event lost",
			slog.String("request_id", requestID),
			slog.String("link_id", d.LinkID),
			slog.String("event_id", eventID),
			slog.String("error", err.Error()))
		return
	}
	h.logger.DebugContext(ctx, "visit event published",
		slog.String("request_id", requestID),
		slog.String("event_id", eventID))
}

// eventOutcome is the metric label of a publish result.
func eventOutcome(err error) string {
	switch {
	case err == nil:
		return "published"
	case errors.Is(err, events.ErrNotConnected):
		return "not_connected"
	case errors.Is(err, events.ErrBlocked):
		return "blocked"
	case errors.Is(err, events.ErrBusy):
		return "busy"
	case errors.Is(err, events.ErrNotConfirmed):
		return "not_confirmed"
	default:
		return "error"
	}
}

// redirect answers 302 Found. 301 is never used: browsers cache it and
// would bypass revocation, TTL and usage limits.
func redirect(w http.ResponseWriter, location string) {
	h := w.Header()
	setPublicHeaders(h)
	h.Set("Location", location)
	w.WriteHeader(http.StatusFound)
}
