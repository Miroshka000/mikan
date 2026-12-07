package billing

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/store/storetest"
)

// A payment never paid is failed step by step; a step the database does not take is told in
// the log, and the payment's own error stands: the admin would otherwise see it pending, or
// failed with no reason on the Payments page, and the log would say nothing.
func TestFailedPaymentStepsNotTakenAreLogged(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	faulty, err := storetest.WithFault(ctx, e.st, func(query string) error {
		if strings.HasPrefix(query, "-- name: SetPaymentStatus ") || strings.HasPrefix(query, "-- name: SetPaymentError ") {
			return errors.New("disk full")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	var logs bytes.Buffer
	s := New(Deps{Store: faulty, Log: slog.New(slog.NewTextHandler(&logs, nil)), Now: func() time.Time { return e.now }})
	s.failPayment(ctx, 42, errors.New("provider down"))
	for _, want := range []string{"billing: payment not marked failed", "billing: payment error not saved", "payment=42", "disk full"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("no %q in the log: %s", want, logs.String())
		}
	}
}
