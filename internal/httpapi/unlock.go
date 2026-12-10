package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
)

// UnlockLimiter limits wrong password attempts per key (short code + client IP).
// It is implemented by ratelimit.Limiter.
type UnlockLimiter interface {
	// Blocked returns the remaining block time, or 0.
	Blocked(ctx context.Context, key string) (time.Duration, error)
	// Fail records a wrong password and returns the block time if the limit
	// has just been reached, or 0.
	Fail(ctx context.Context, key string) (time.Duration, error)
	// Reset clears the failure counter after a correct password.
	Reset(ctx context.Context, key string) error
}

// maxUnlockBody limits the form body; a password needs far less.
const maxUnlockBody = 4 << 10

// Messages shown above the password form.
const (
	formHintEmpty = "Введите пароль."
	formHintWrong = "Неверный пароль."
)

// unlock handles POST /{short_code}/unlock: checks the password through
// Link Service and redirects on success. The password is read only from the
// form body, never from the URL, and is never logged.
func (h *redirectHandler) unlock(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !validShortCode(code) {
		setResult(r, resultNotFound)
		renderMessage(w, http.StatusNotFound, pageNotFound)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUnlockBody)
	if err := r.ParseForm(); err != nil {
		setResult(r, resultBadRequest)
		status := http.StatusBadRequest
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			status = http.StatusRequestEntityTooLarge
		}
		renderMessage(w, status, pageBadRequest)
		return
	}
	// PostForm holds body fields only: a password in the query is ignored.
	password := r.PostForm.Get("password")
	if password == "" {
		setResult(r, resultForm)
		renderPasswordForm(w, http.StatusUnauthorized, code, formHintEmpty)
		return
	}

	key := code + "|" + clientIP(r, h.trusted).String()
	if left := h.blockedFor(r, key); left > 0 {
		h.tooManyAttempts(w, r, left)
		return
	}

	d, err := h.link.Authorize(r.Context(), code, &password, RequestIDFromContext(r.Context()))
	if err != nil {
		h.linkFailure(w, r, err)
		return
	}

	switch d.Outcome {
	case linkclient.Allowed:
		if err := h.limiter.Reset(r.Context(), key); err != nil {
			h.limiterFailure(r, "reset", err)
		}
		h.allow(w, r, d)
	case linkclient.PasswordInvalid:
		block, err := h.limiter.Fail(r.Context(), key)
		if err != nil {
			h.limiterFailure(r, "fail", err)
		}
		if block > 0 {
			h.logger.WarnContext(r.Context(), "unlock attempts limit reached",
				slog.String("request_id", RequestIDFromContext(r.Context())),
				slog.String("block", block.String()))
			h.tooManyAttempts(w, r, block)
			return
		}
		setResult(r, resultPasswordInvalid)
		renderPasswordForm(w, http.StatusUnauthorized, code, formHintWrong)
	case linkclient.PasswordRequired:
		// Not expected with a password; never redirect.
		h.logger.WarnContext(r.Context(), "link service returned password_required with password",
			slog.String("request_id", RequestIDFromContext(r.Context())))
		setResult(r, resultForm)
		renderPasswordForm(w, http.StatusUnauthorized, code, formHintEmpty)
	default:
		h.respondUnavailableLink(w, r, d)
	}
}

// blockedFor returns the remaining block time. If Redis is unavailable the
// check is skipped (fail open, see docs/contracts/link-authorize.md).
func (h *redirectHandler) blockedFor(r *http.Request, key string) time.Duration {
	left, err := h.limiter.Blocked(r.Context(), key)
	if err != nil {
		h.limiterFailure(r, "check", err)
		return 0
	}
	return left
}

func (h *redirectHandler) limiterFailure(r *http.Request, op string, err error) {
	h.metrics.DependencyError(metrics.DependencyRedis)
	h.logger.WarnContext(r.Context(), "unlock rate limiter unavailable, attempt not limited",
		slog.String("request_id", RequestIDFromContext(r.Context())),
		slog.String("op", op),
		slog.String("error", err.Error()))
}

// tooManyAttempts answers 429 with Retry-After in whole seconds.
func (h *redirectHandler) tooManyAttempts(w http.ResponseWriter, r *http.Request, left time.Duration) {
	setResult(r, resultRateLimited)
	seconds := int(math.Ceil(left.Seconds()))
	minutes := int(math.Ceil(left.Minutes()))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	renderMessage(w, http.StatusTooManyRequests, pageData{
		Title:   "Слишком много попыток",
		Message: fmt.Sprintf("Слишком много неверных паролей. Попробуйте снова через %d мин.", minutes),
	})
}
