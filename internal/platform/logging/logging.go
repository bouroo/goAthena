// Package logging builds the process slog handler.
package logging

import (
	"io"
	"log/slog"
)

// New returns a handler writing to w. format is "json" or "text"; the caller
// validates it, so anything else falls back to json.
func New(w io.Writer, level slog.Level, format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if format == "text" {
		h = slog.NewTextHandler(w, opts)
	} else {
		h = slog.NewJSONHandler(w, opts)
	}
	return slog.New(h)
}
