package v3store

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// A backlog larger than a batch goes whole in one sweep, a batch at a time; the live answer
// stays.
func TestSweepTakesTheWholeBacklog(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	now := time.Unix(1_800_000_000, 0)
	const backlog = 2*sweepBatch + 500
	exec(t, st, `INSERT INTO addon_idempotency (iid, key, request_sha256, status, body, created_at, expires_at)
		SELECT 'subs', 'k-' || n, repeat('0', 64), 200, '', 1, $1 FROM generate_series(1, $2::INT) n`, now.Unix(), backlog)
	exec(t, st, `INSERT INTO addon_idempotency (iid, key, request_sha256, status, body, created_at, expires_at)
		VALUES ('subs', 'live', repeat('0', 64), 200, '', 1, $1)`, now.Add(time.Second).Unix())

	if err := Sweep(context.Background(), st.Q, now); err != nil {
		t.Fatal(err)
	}
	var left []string
	rows, err := st.DB.QueryContext(context.Background(), `SELECT key FROM addon_idempotency`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		left = append(left, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0] != "live" {
		t.Fatalf("after the sweep: %d answers (%v…), want the live one", len(left), left[:min(len(left), 3)])
	}
}

// The database counts every window of budgets.yaml but the rate's second (memory), and the
// sweep keeps each window's row a day past its end: a new window there must be one
// v3auth.BudgetWindows knows, or its row would go while the window still counts.
func TestSweepOutlastsEveryBudgetWindow(t *testing.T) {
	for _, name := range slices.Sorted(maps.Keys(spec.Budgets)) {
		b := spec.Budgets[name]
		if b.Window == "" || b.Window == "1s" {
			continue
		}
		window, counted := v3auth.BudgetWindows[b.Window]
		if !counted {
			t.Errorf("budget %s: window %q is not in v3auth.BudgetWindows", name, b.Window)
			continue
		}
		if budgetUseKeep < window+24*time.Hour {
			t.Errorf("budget %s: its row is swept %v after its window's start, sooner than a day past the end", name, budgetUseKeep)
		}
	}
}
