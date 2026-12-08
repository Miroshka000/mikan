package autotune

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/storetest"
)

// An automatic change the journal does not take is told in the log, with what it was: the
// change itself is made, and the admin would find no trace of it otherwise.
func TestJournalNotWrittenIsLogged(t *testing.T) {
	e := setup(t)
	faulty, err := storetest.WithFault(e.ctx, e.st, func(query string) error {
		if strings.HasPrefix(query, "-- name: InsertAudit ") {
			return errors.New("disk full")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	var logs bytes.Buffer
	tu := &Tuner{st: faulty, log: slog.New(slog.NewTextHandler(&logs, nil))}
	tu.journal(e.ctx, e.now, audit.Entry{Action: "auto.relay_port", TargetType: "node", TargetID: "2"})
	for _, want := range []string{"autotune: journal not written", "action=auto.relay_port", "target=2", "disk full"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("no %q in the log: %s", want, logs.String())
		}
	}
}
