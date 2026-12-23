package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// The addons' requests that hold every connection of theirs leave the panel its own, and a slow
// statement of one ends within seconds.
func TestAddonsKeepToTheirConnections(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	addon := ForAddon(ctx)
	of := pools{panel: st.DB, addons: st.addons}
	var held []*sql.Tx
	defer func() {
		for _, tx := range held {
			_ = tx.Rollback()
		}
	}()
	for range addonPoolSize {
		tx, err := of.of(addon).BeginTx(addon, nil)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, tx)
	}
	short, cancel := context.WithTimeout(addon, 200*time.Millisecond)
	defer cancel()
	if _, err := st.Q.CountPromoCodes(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("one more request of an addon: %v, want it to wait", err)
	}
	soon, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := st.Q.CountPromoCodes(soon); err != nil {
		t.Errorf("the panel beside them: %v", err)
	}
	for kind, want := range map[session]string{addonSession: "5s", runtimeSession: "30s"} {
		conn := st.DB
		if kind == addonSession {
			conn = st.addons
			conn.SetMaxOpenConns(addonPoolSize + 1)
		}
		var timeout string
		if err := conn.QueryRowContext(ctx, "SHOW statement_timeout").Scan(&timeout); err != nil || timeout != want {
			t.Errorf("session %d: statement_timeout %q %v, want %s", kind, timeout, err, want)
		}
	}
}
