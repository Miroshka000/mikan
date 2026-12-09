package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/config"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/storetest"
)

// An action done from the shell stays done when the activity log does not take its entry:
// the admin is warned on stderr, and stdout stays the bare port the host script opens.
func TestActivityLogMissIsAWarning(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	faulty, err := storetest.WithFault(ctx, st, func(query string) error {
		if strings.HasPrefix(query, "-- name: InsertAudit ") {
			return errors.New("disk full")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	var out, errOut bytes.Buffer
	if err := inboundCmd(ctx, faulty, config.Config{}, []string{"add", "anytls"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "2083/tcp\n" {
		t.Fatalf("stdout must stay the bare port: %q", out.String())
	}
	if want := "Warning: the activity log did not record cli.inbound_create: disk full"; !strings.Contains(errOut.String(), want) {
		t.Fatalf("no %q on stderr: %q", want, errOut.String())
	}
}
