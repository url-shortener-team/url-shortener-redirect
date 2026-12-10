// Package linkclient calls the internal authorize operation of Link Service.
// The contract is described in docs/contracts/link-authorize.md.
package linkclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/config"
)

// Outcome is the decision of Link Service about a transition.
type Outcome int

// Possible outcomes of Authorize.
const (
	// Allowed: the use is counted, redirect to Decision.OriginalURL.
	Allowed Outcome = iota + 1
	// NotFound: the short code does not exist.
	NotFound
	// Gone: the link is revoked, expired or its limit is reached.
	Gone
	// PasswordRequired: the link is protected and no password was given.
	PasswordRequired
	// PasswordInvalid: the given password is wrong.
	PasswordInvalid
)

func (o Outcome) String() string {
	switch o {
	case Allowed:
		return "allowed"
	case NotFound:
		return "not_found"
	case Gone:
		return "gone"
	case PasswordRequired:
		return "password_required"
	case PasswordInvalid:
		return "password_invalid"
	default:
		return fmt.Sprintf("outcome(%d)", int(o))
	}
}

// Decision is the result of Authorize. LinkID and OriginalURL are set only
// for Allowed; Reason holds the Link Service code for Gone.
type Decision struct {
	Outcome     Outcome
	LinkID      string
	OriginalURL string
	Reason      string
}

// Errors returned by Authorize for failures (not for decisions).
var (
	// ErrUnauthorized means Link Service rejected the service token.
	ErrUnauthorized = errors.New("link service rejected the service token")
	// ErrUnavailable covers timeouts, network errors, 5xx and malformed responses.
	ErrUnavailable = errors.New("link service unavailable")
)

const (
	maxResponseBytes = 64 << 10
	requestIDHeader  = "X-Request-ID"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Client calls Link Service. It is safe for concurrent use.
type Client struct {
	baseURL string
	token   config.Secret
	timeout time.Duration
	http    *http.Client
}

// New returns a client for the given configuration.
func New(cfg config.LinkConfig) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 32
	return &Client{
		baseURL: cfg.BaseURL,
		token:   cfg.Token,
		timeout: cfg.Timeout,
		http: &http.Client{
			Transport: transport,
			// Never follow redirects from an internal service.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

type authorizeRequest struct {
	Password *string `json:"password,omitempty"`
}

type authorizeResponse struct {
	LinkID      string `json:"link_id"`
	OriginalURL string `json:"original_url"`
}

type errorResponse struct {
	Code string `json:"code"`
}

// Authorize asks Link Service whether the transition by shortCode is allowed
// and, if so, atomically counts the use. A nil password means "not given".
// requestID is forwarded for log correlation. Errors are returned only for
// failures; they wrap ErrUnavailable or ErrUnauthorized and never contain
// the token, the password or the short code.
func (c *Client) Authorize(ctx context.Context, shortCode string, password *string, requestID string) (Decision, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	// The password is sent to Link Service by contract (internal network, never logged).
	body, err := json.Marshal(authorizeRequest{Password: password}) //nolint:gosec // G117: intentional, see comment above
	if err != nil {
		return Decision{}, fmt.Errorf("%w: encode request: %w", ErrUnavailable, err)
	}
	endpoint := c.baseURL + "/internal/links/" + url.PathEscape(shortCode) + "/authorize"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Decision{}, fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token.Reveal())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if requestID != "" {
		req.Header.Set(requestIDHeader, requestID)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// *url.Error includes the URL with the short code; keep only the cause.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return Decision{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return Decision{}, fmt.Errorf("%w: read response: %w", ErrUnavailable, err)
	}
	if len(raw) > maxResponseBytes {
		return Decision{}, fmt.Errorf("%w: response larger than %d bytes", ErrUnavailable, maxResponseBytes)
	}
	return decode(resp.StatusCode, raw)
}

func decode(status int, raw []byte) (Decision, error) {
	if status == http.StatusOK {
		var ok authorizeResponse
		if err := json.Unmarshal(raw, &ok); err != nil {
			return Decision{}, fmt.Errorf("%w: decode 200 response: %w", ErrUnavailable, err)
		}
		if !uuidPattern.MatchString(ok.LinkID) {
			return Decision{}, fmt.Errorf("%w: 200 response has invalid link_id", ErrUnavailable)
		}
		if !isHTTPURL(ok.OriginalURL) {
			return Decision{}, fmt.Errorf("%w: 200 response has invalid original_url", ErrUnavailable)
		}
		return Decision{Outcome: Allowed, LinkID: ok.LinkID, OriginalURL: ok.OriginalURL}, nil
	}

	var e errorResponse
	_ = json.Unmarshal(raw, &e) // a missing or malformed code is handled below

	switch {
	case status == http.StatusGone:
		// Any 410 forbids the transition, even with an unknown code.
		return Decision{Outcome: Gone, Reason: e.Code}, nil
	case status == http.StatusNotFound && e.Code == "link_not_found":
		return Decision{Outcome: NotFound}, nil
	case status == http.StatusUnauthorized && e.Code == "password_required":
		return Decision{Outcome: PasswordRequired}, nil
	case status == http.StatusUnauthorized && e.Code == "password_invalid":
		return Decision{Outcome: PasswordInvalid}, nil
	case status == http.StatusUnauthorized:
		return Decision{}, ErrUnauthorized
	default:
		// Includes 404 without link_not_found (wrong LINK_SERVICE_URL), 422, 5xx.
		return Decision{}, fmt.Errorf("%w: unexpected status %d code %q", ErrUnavailable, status, e.Code)
	}
}

// isHTTPURL reports whether s is an absolute http(s) URL with a host.
// It guards users against javascript:, data: and similar schemes.
func isHTTPURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
