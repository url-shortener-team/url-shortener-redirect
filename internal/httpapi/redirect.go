package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
)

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
	limiter UnlockLimiter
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
		setResult(r, resultRedirect)
		redirect(w, d.OriginalURL)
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

// redirect answers 302 Found. 301 is never used: browsers cache it and
// would bypass revocation, TTL and usage limits.
func redirect(w http.ResponseWriter, location string) {
	h := w.Header()
	setPublicHeaders(h)
	h.Set("Location", location)
	w.WriteHeader(http.StatusFound)
}
