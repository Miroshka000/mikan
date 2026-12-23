package v3store

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/storetest"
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

// The values of the addons' KV past their end go a batch a statement, whoever wrote them: one
// statement for a backlog would go past its timeout and delete nothing.
func TestSweepExpiredKV(t *testing.T) {
	st := openStore(t)
	now := time.Unix(1_800_000_000, 0)
	exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, expires_at, updated_at)
		SELECT 'v2-addon', 'past-' || n, 'v', 1, $1::BIGINT, 1 FROM generate_series(1, 2500) n
		UNION ALL VALUES ('v2-addon', 'live', 'v'::BYTEA, 1, $1::BIGINT + 1, 1), ('v2-addon', 'kept', 'v', 1, NULL, 1)`, now.Unix())
	statements := 0
	counted, err := storetest.WithFault(context.Background(), st, func(query string) error {
		if strings.HasPrefix(query, "-- name: PruneAddonKV ") {
			statements++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { counted.Close() })

	if err := Sweep(context.Background(), counted.Q, now); err != nil {
		t.Fatal(err)
	}
	if left := countRows(t, st, `SELECT count(*) FROM addon_kv WHERE key IN ('live', 'kept')`); left != 2 || countRows(t, st, `SELECT count(*) FROM addon_kv`) != 2 {
		t.Errorf("the sweep leaves %d of the two values not past their end, or some past it", left)
	}
	if statements != 3 {
		t.Errorf("2500 values went in %d statements, want 3", statements)
	}
}

// An installation removed RemovedKeep ago goes with its KV and the handles of its accounts
// (§9.4), a backlog of KV larger than a batch included; one removed since keeps both, as a
// running one does.
func TestSweepRemovedInstallations(t *testing.T) {
	st := openStore(t)
	now := time.Unix(1_800_000_000, 0)
	for iid, removed := range map[string]time.Duration{"gone": RemovedKeep, "recent": RemovedKeep - time.Second, "live": 0} {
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

	if err := Sweep(context.Background(), st.Q, now); err != nil {
		t.Fatal(err)
	}
	for iid, want := range map[string]int{"gone": 0, "recent": 1, "live": 1} {
		if got := countRows(t, st, `SELECT count(*) FROM addon_installs WHERE iid = $1`, iid); got != want {
			t.Errorf("%s: %d rows, want %d", iid, got, want)
		}
		if got := countRows(t, st, `SELECT count(*) FROM addon_account_refs WHERE iid = $1`, iid); got != want {
			t.Errorf("%s: %d handles, want %d", iid, got, want)
		}
		if got := countRows(t, st, `SELECT count(*) FROM addon_kv WHERE addon_id = $1`, iid); got != 3*want {
			t.Errorf("%s: %d keys, want %d", iid, got, 3*want)
		}
	}
}

// The KV of a removed installation goes a batch at a time, each in a transaction of its own,
// so the sweep passes over an installation whose row another transaction holds, without
// waiting for it: one taken back (§9.4) keeps all of its KV, never what the batches before it
// left, and its row.
func TestSweepPassesOverAnInstallationTakenBack(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	addInstall(t, st, "back", 3)
	addInstall(t, st, "bare", 3) // it kept no KV
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = $1`, now.Add(-RemovedKeep-time.Hour).Unix())
	exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, updated_at)
		SELECT 'back', 'k-' || n, '\x00', 1, 1 FROM generate_series(1, 3) n`)
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // committed by the test, or rolled back here
	if _, err := tx.ExecContext(ctx, `SELECT iid FROM addon_installs FOR UPDATE`); err != nil {
		t.Fatal(err)
	}

	if err := Sweep(ctx, st.Q, now); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE addon_installs SET state = 'installing', removed_at = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := Sweep(ctx, st.Q, now); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, st, `SELECT count(*) FROM addon_kv WHERE addon_id = 'back'`); got != 3 {
		t.Errorf("the installation taken back has %d of its 3 keys", got)
	}
	if got := countRows(t, st, `SELECT count(*) FROM addon_installs`); got != 2 {
		t.Errorf("%d of the 2 installations taken back", got)
	}
}

// A signed version is one set of bytes for good, as each publication has a version of its own
// (§3.2): the sweep keeps a signed manifest nothing refers to any more, of the version an
// update left and of an installation it removed, so a rollback to that version with other
// bytes (§2.7) is refused after the sweep as before it. An unsigned local manifest goes once
// nothing refers to it.
func TestSweepKeepsWhatASignedVersionWas(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	left := sha256Hex(manifestBody("acme/subs", "1.4.0"))
	update := addManifest(t, st, "acme/subs", "1.5.0")
	exec(t, st, `UPDATE addon_installs SET version = '1.5.0', manifest_sha256 = $1 WHERE iid = 'subs'`, update)
	exec(t, st, `UPDATE addon_grants_v3 SET manifest_sha256 = $1`, update)
	addInstall(t, st, "gone", 3)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = $1 WHERE iid = 'gone'`, now.Add(-RemovedKeep).Unix())
	running, rebuilt := addLocalManifest(t, st, "dev", 1), addLocalManifest(t, st, "dev", 2)
	addLocalInstall(t, st, "dev", running)

	if err := Sweep(ctx, st.Q, now); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string]struct {
		sha256 string
		want   int
	}{
		"the version the update left": {left, 1},
		"the update":                  {update, 1},
		"the removed installation's":  {sha256Hex(manifestBody("acme/gone", "1.4.0")), 1},
		"the local build that runs":   {running, 1},
		"a local build nothing runs":  {rebuilt, 0},
	} {
		if got := countRows(t, st, `SELECT count(*) FROM addon_manifests WHERE sha256 = $1`, c.sha256); got != c.want {
			t.Errorf("%s: %d manifests, want %d", what, got, c.want)
		}
	}
	swapped := []byte(`{"manifest": 3, "ref": "acme/subs", "version": "1.4.0", "swapped": true}`)
	_, err := st.DB.ExecContext(ctx, `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
		VALUES ($1, $2, $3, 'acme/subs', '1.4.0', $4, 2)`, sha256Hex(swapped), swapped, make([]byte, 64), publisherFP)
	if name := constraintOf(err); name != "addon_manifests_signed_version" {
		t.Fatalf("other bytes of 1.4.0 after the sweep: %v, want refused by addon_manifests_signed_version", err)
	}
}
