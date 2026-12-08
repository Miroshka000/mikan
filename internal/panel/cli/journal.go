package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"mikan/internal/panel/audit"
	"mikan/internal/panel/store"
)

// journal writes an admin's action from the shell to the panel's activity log. The action
// is done by then, so an entry the log did not take is a warning on stderr, not the
// command's failure; stdout stays what scripts read (inbound add prints the port alone).
func journal(ctx context.Context, st *store.Store, e audit.Entry, stderr io.Writer) {
	if err := audit.Write(ctx, st.Q, time.Now(), e); err != nil {
		fmt.Fprintf(stderr, "Warning: the activity log did not record %s: %v\n", e.Action, err)
	}
}
