package egresslog

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// noon is when the tests start, and hour the hour of the journal it is in.
var (
	noon = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	hour = noon.Unix()
)

// world is a panel with some installations and the egress proxy beside it, which writes into the
// spool as the real one does.
type world struct {
	t     *testing.T
	st    *store.Store
	log   *Store
	in    *Ingester
	spool string
	proxy *egress.Journal
	now   time.Time
}

func newWorld(t *testing.T, iids ...string) *world {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, st: st, spool: t.TempDir(), now: noon}
	if w.proxy, err = egress.NewJournal(w.spool); err != nil {
		t.Fatal(err)
	}
	w.log = NewStore(st, func() time.Time { return w.now })
	w.in = NewIngester(w.log, w.spool, slog.New(slog.DiscardHandler))
	w.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
		VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/any', '1.0.0', 1)`)
	for _, iid := range iids {
		w.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT $1, 'local/' || $1, 'local', 3, '1.0.0', 'sha256:build', sha256, 'local', 'running', 1, 1 FROM addon_manifests`, iid)
	}
	return w
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// lines are what a query of one text column gives.
func (w *world) lines(query string, args ...any) []string {
	w.t.Helper()
	rows, err := w.st.DB.QueryContext(context.Background(), query, args...)
	if err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// journal is the whole journal, a line a row: whose, how many hours after noon, host and port, by
// which way out and with what result; the connections, the bytes up and down, the requests with a
// secret.
func (w *world) journal() []string {
	w.t.Helper()
	return w.lines(`SELECT concat_ws(' ', iid, (hour - $1) / 3600, host || ':' || port, kind, result, conns, up, down, with_secret)
		FROM addon_egress_log ORDER BY iid, hour, host, port, kind, result`, hour)
}

func (w *world) wantJournal(want ...string) {
	w.t.Helper()
	if got := w.journal(); !slices.Equal(got, want) {
		w.t.Errorf("the journal is\n%q\nwant\n%q", got, want)
	}
}

// used are the budgets spent, a line a row: whose, how many days after noon's, the scope, the bytes.
func (w *world) used() []string {
	w.t.Helper()
	return w.lines(`SELECT concat_ws(' ', iid, (window_start - $1) / 86400, scope, used) FROM addon_budget_use
		WHERE budget = 'egress_mib_per_day' ORDER BY iid, window_start, scope`, egress.Day(noon))
}

func (w *world) wantUsed(want ...string) {
	w.t.Helper()
	if got := w.used(); !slices.Equal(got, want) {
		w.t.Errorf("the budgets are %q, want %q", got, want)
	}
}

// flush has the proxy bring what it wrote down, with the readings of its odometer, to the spool.
func (w *world) flush(readings ...egress.Reading) {
	w.t.Helper()
	if err := w.proxy.Flush(readings, w.now); err != nil {
		w.t.Fatal(err)
	}
}

// ingest is a round of the panel that must not fail.
func (w *world) ingest() Taken {
	w.t.Helper()
	taken, err := w.in.Round(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return taken
}

// files are the names in the spool, whatever they are.
func (w *world) files() []string {
	w.t.Helper()
	entries, err := os.ReadDir(w.spool)
	if err != nil {
		w.t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}

func (w *world) wantFiles(want ...string) {
	w.t.Helper()
	if got := w.files(); !slices.Equal(got, want) {
		w.t.Errorf("the spool has %q, want %q", got, want)
	}
}

// put writes a file of the spool, a finished one's name for each n, and gives its name.
func (w *world) put(n int, content string) string {
	w.t.Helper()
	name := fmt.Sprintf("%013d-%016x-%08d.jsonl", w.now.UnixMilli(), 7, n)
	w.write(name, []byte(content))
	return name
}

func (w *world) write(name string, content []byte) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.spool, name), content, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(name string) []byte {
	w.t.Helper()
	raw, err := os.ReadFile(filepath.Join(w.spool, name))
	if err != nil {
		w.t.Fatal(err)
	}
	return raw
}
