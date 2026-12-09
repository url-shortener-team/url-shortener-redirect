// Package logging builds the structured JSON logger used by the service.
package logging

import (
	"io"
	"log/slog"
)

// ServiceName is added to every log record as the "service" attribute.
const ServiceName = "redirect"

// New returns a JSON logger writing to w with UTC timestamps and the
// "service" attribute set.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
				a.Value = slog.TimeValue(a.Value.Time().UTC())
			}
			return a
		},
	})
	return slog.New(h).With(slog.String("service", ServiceName))
}
