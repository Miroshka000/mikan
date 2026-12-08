package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// A request whose client went away ends with its context canceled: that is no fault of the
// panel's, and the log must not call it an internal error.
func TestCanceledRequestIsNoInternalError(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	logInternal(log, 500, fmt.Errorf("list users: %w", context.Canceled))
	if got := buf.String(); strings.Contains(got, "level=ERROR") || !strings.Contains(got, "level=DEBUG") {
		t.Fatalf("a canceled request is logged %q, want a debug line", got)
	}

	buf.Reset()
	logInternal(log, 500, errors.New("duplicate key value violates unique constraint"))
	if got := buf.String(); !strings.Contains(got, "level=ERROR") || !strings.Contains(got, "api internal error") {
		t.Fatalf("an internal error is logged %q, want an error line", got)
	}

	buf.Reset()
	logInternal(log, 504, fmt.Errorf("node: %w", context.DeadlineExceeded))
	if got := buf.String(); !strings.Contains(got, "level=ERROR") {
		t.Fatalf("a timeout is logged %q, want an error line: the panel ran out of time, not the client", got)
	}
}
