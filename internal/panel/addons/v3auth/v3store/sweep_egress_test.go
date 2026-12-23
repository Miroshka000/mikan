package v3store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
)

// A row of the journal of what addons sent out lives 30 days from its hour, a backlog larger than a
// batch goes whole, and the name of a file taken in stays a day.
func TestSweepTakesOldEgressRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	now := time.Unix(1_800_000_000, 0)
	edge := now.Add(-egressLogKeep).Unix()
	exec(t, st, `INSERT INTO addon_egress_log (iid, hour, host, port, kind, result, conns, up, down, with_secret)
		SELECT 'subs', $1 - 3600, 'h' || n, 443, 'proxy', 'ok', 1, 1, 1, 0 FROM generate_series(1, $2::INT) n`, edge, 2*sweepBatch+5)
	exec(t, st, addEgressRow, "subs", edge)
	exec(t, st, addEgressRow, "subs", now.Unix())
	for name, age := range map[string]time.Duration{"old": egressFilesKeep + time.Second, "day": egressFilesKeep, "new": 0} {
		exec(t, st, `INSERT INTO addon_egress_files (name, at) VALUES ($1, $2)`, name, now.Add(-age).Unix())
	}

	if err := Sweep(context.Background(), st.Q, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, st, `SELECT count(*) FROM addon_egress_log`); n != 2 {
		t.Errorf("%d rows are left, want the one of 30 days ago and today's", n)
	}
	if n := countRows(t, st, `SELECT count(*) FROM addon_egress_files WHERE name <> 'old'`); n != 2 || countRows(t, st, `SELECT count(*) FROM addon_egress_files`) != 2 {
		t.Errorf("%d names of a day are left, want 2 and no older one", n)
	}
}

// What an installation sent out is asked after it is gone (В21): a removal leaves its journal, which
// the sweep takes in its time like any other's, before the row of the installation.
func TestRemovedInstallationKeepsItsEgressLog(t *testing.T) {
	w := newGrantWorld(t)
	ctx := context.Background()
	removedAt := worldStart.Truncate(time.Hour)
	exec(t, w.st, addEgressRow, worldIID, removedAt.Unix())
	if err := w.st.Tx(ctx, func(q *db.Queries) error {
		_, err := w.grants.Remove(ctx, q, worldIID, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		after time.Duration
		want  string
	}{
		{29 * 24 * time.Hour, "1 1"},
		{RemovedKeep + time.Hour, "0 0"},
	} {
		if err := Sweep(ctx, w.st.Q, worldStart.Add(c.after)); err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprintf("%d %d", countRows(t, w.st, `SELECT count(*) FROM addon_egress_log`), countRows(t, w.st, `SELECT count(*) FROM addon_installs`))
		if got != c.want {
			t.Errorf("%s after the removal: %s rows of the journal and installations, want %s", c.after, got, c.want)
		}
	}
}

// A count of what an installation did as the bot, read or was refused lives 180 days from its hour.
func TestSweepTakesOldCounts(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	now := time.Unix(1_800_000_000, 0)
	for _, hour := range []int64{now.Add(-useKeep).Unix() - 3600, now.Add(-useKeep).Unix(), now.Unix()} {
		exec(t, st, `INSERT INTO addon_bot_use (iid, hour, kind, n) VALUES ('subs', $1, 'sent', 1)`, hour)
		exec(t, st, `INSERT INTO addon_activity (iid, hour, kind, what, detail, calls, objects) VALUES ('subs', $1, 'read', 'users:read', 'all', 1, 1)`, hour)
	}
	if err := Sweep(context.Background(), st.Q, now); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"addon_bot_use", "addon_activity"} {
		if n := countRows(t, st, `SELECT count(*) FROM `+table); n != 2 {
			t.Errorf("%s: %d rows are left, want 2", table, n)
		}
	}
}
