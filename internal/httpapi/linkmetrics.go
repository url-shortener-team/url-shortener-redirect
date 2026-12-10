package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
)

// instrumentedLink records the outcome and latency of every authorize call.
type instrumentedLink struct {
	next    Authorizer
	metrics *metrics.Metrics
}

func instrumentLink(next Authorizer, m *metrics.Metrics) Authorizer {
	return instrumentedLink{next: next, metrics: m}
}

func (l instrumentedLink) Authorize(ctx context.Context, shortCode string, password *string, requestID string) (linkclient.Decision, error) {
	start := time.Now()
	d, err := l.next.Authorize(ctx, shortCode, password, requestID)
	outcome := d.Outcome.String()
	if err != nil {
		outcome = "error"
		switch {
		case ctx.Err() != nil:
			// The visitor went away; Link Service is not at fault.
			outcome = "canceled"
		case errors.Is(err, linkclient.ErrUnauthorized):
			outcome = "unauthorized"
		case errors.Is(err, linkclient.ErrUnavailable):
			outcome = "unavailable"
		}
		if outcome != "canceled" {
			l.metrics.DependencyError(metrics.DependencyLink)
		}
	}
	l.metrics.ObserveLinkCall(outcome, time.Since(start))
	return d, err
}
