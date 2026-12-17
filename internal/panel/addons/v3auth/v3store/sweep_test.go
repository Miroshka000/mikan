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

// An installation removed 30 days ago goes with its KV and the handles of its accounts (§9.4),
// a backlog of KV larger than a batch included; one removed since keeps both, as a running one
// does. A manifest goes once nothing refers to it.
func TestSweepRemovedInstallations(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	day := 24 * time.Hour
	for iid, removed := range map[string]time.Duration{"gone": 31 * day, "recent": 29 * day, "live": 0} {
		addInstall(t, st, iid, 3)
		if removed > 0 {
			exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = $2 WHERE iid = $1`, iid, now.Add(-removed).Unix())
		}
		keys := 3
		if iid == "gone" {
			keys = 2*sweepBatch + 5
		}
		exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, updated_at)
			SELECT $1, 'k-' || n, '\x00', 1, 1 FROM generate_series(1, $2::INT) n`, iid, keys)
		exec(t, st, `INSERT INTO addon_account_refs (iid, ref, tg_id) VALUES ($1, 'acc_' || $1, 7)`, iid)
	}
	stale := addManifest(t, st, "acme/live", "1.3.0")

	if err := Sweep(ctx, st.Q, now); err != nil {
		t.Fatal(err)
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := st.DB.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for iid, want := range map[string]int{"gone": 0, "recent": 1, "live": 1} {
		if got := count(`SELECT count(*) FROM addon_installs WHERE iid = $1`, iid); got != want {
			t.Errorf("%s: %d rows, want %d", iid, got, want)
		}
		if got := count(`SELECT count(*) FROM addon_account_refs WHERE iid = $1`, iid); got != want {
			t.Errorf("%s: %d handles, want %d", iid, got, want)
		}
		if got := count(`SELECT count(*) FROM addon_kv WHERE addon_id = $1`, iid); got != 3*want {
			t.Errorf("%s: %d keys, want %d", iid, got, 3*want)
		}
	}
	for sha, want := range map[string]int{
		sha256Hex(manifestBody("acme/recent", "1.4.0")): 1, stale: 0,
	} {
		if got := count(`SELECT count(*) FROM addon_manifests WHERE sha256 = $1`, sha); got != want {
			t.Errorf("manifest %s: %d rows, want %d", sha, got, want)
		}
	}
	if got := count(`SELECT count(*) FROM addon_manifests WHERE ref = 'acme/gone'`); got != 0 {
		t.Errorf("the manifest of the installation swept: %d rows", got)
	}
}
