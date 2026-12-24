package v3migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/store/testdb"
)

// The tests here are not CI's: test/addons-migrate/run.sh runs them, each with its variable.
const (
	// realDumpVar names a dump of a panel from before v3: backup.dump of a copy mikan backup made.
	realDumpVar = "MIKAN_REAL_DUMP"
	// bigKVVar, when set, has the panel move with a KV as big as one may be.
	bigKVVar = "MIKAN_MOVE_BIG"
)

// The database of a real panel goes over by a plan made of what the addons left in it. An addon of the test's
// has every credential of that panel in its KV, and none is there after it. The dump has personal data and
// live keys: only numbers, outcomes and codes are printed, on a failure too.
func TestARealDatabaseGoesOver(t *testing.T) {
	dump := os.Getenv(realDumpVar)
	if dump == "" {
		t.Skip(realDumpVar + " names no dump")
	}
	w := restoredWorld(t, dump)
	made := w.count(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) SELECT 'move-probe', n::TEXT, convert_to(v, 'UTF8'), 1, 1 FROM (
		SELECT row_number() OVER () AS n, v FROM (
			SELECT json_build_object('link', 'https://panel.example.com/' || (SELECT value::JSONB #>> '{}' FROM settings WHERE key = 'sub_path') || '/' || sub_token)::TEXT AS v FROM users
			UNION ALL SELECT sub_token FROM users
			UNION ALL SELECT token FROM legacy_sub_tokens
			UNION ALL SELECT 'the secret is ' || secret FROM webhook_endpoints
			UNION ALL SELECT json_build_object('s', value::JSONB #>> '{}')::TEXT FROM settings WHERE key IN ('tg_token', 'tg_backup_password') AND length(value) > 20) c WHERE v IS NOT NULL) l`)
	if found := w.credentialsInKV(); found != made {
		t.Errorf("%d of the %d credentials of the panel are found in the KV", found, made)
	}
	const rest = `SELECT md5(concat_ws('|', (SELECT string_agg(u::TEXT, '|' ORDER BY u.id) FROM users u), (SELECT string_agg(p::TEXT, '|' ORDER BY p.id) FROM payments p),
		(SELECT string_agg(s::TEXT, '|' ORDER BY s.key) FROM settings s WHERE NOT starts_with(s.key, 'addon.') AND s.key NOT IN ('addons.bot_auto'))))`
	before := w.text(rest)

	p := w.planOfTraces()
	w.host(p)
	began := time.Now()
	over, err := w.r.round(t.Context(), false)
	if err != nil {
		t.Fatalf("the move: %s", Code(err)) // the error may name an addon
	}
	t.Logf("the plan has %d to go over, %d to install and %d to stop; carried out in %s", len(p.Adopt), len(p.Install), len(p.Stop), time.Since(began).Round(time.Millisecond))
	t.Logf("outcomes: %s", w.text(`SELECT COALESCE(string_agg(line, '; '), 'none') FROM (SELECT concat_ws(' ', count(*), 'of protocol', protocol, outcome, code) AS line
		FROM addon_migrations GROUP BY protocol, outcome, code ORDER BY protocol, outcome, code) l`))
	t.Logf("warnings: %s", w.text(`SELECT COALESCE(string_agg(line, '; '), 'none') FROM (SELECT count(*) || ' ' || (v->>'code') AS line
		FROM addon_migrations m, jsonb_array_elements(m.warnings) v GROUP BY v->>'code' ORDER BY 1) l`))
	t.Logf("credentials: %s", w.text(`SELECT COALESCE(string_agg(line, '; '), 'none') FROM (SELECT sum(count) || ' ' || kind || ' in ' || source AS line
		FROM addon_found_credentials GROUP BY kind, source ORDER BY kind, source) l`))
	if !over || w.mark().State != StateDone {
		t.Errorf("the move is not over, the mark is %s %s", w.mark().State, w.mark().Code)
	}
	if left := w.credentialsInKV(); left != 0 {
		t.Errorf("%d credentials are left in the KVs", left)
	}
	if leaks := w.leaks(); len(leaks) != 0 {
		t.Errorf("the providers' keys are in the open: %q", leaks)
	}
	if w.text(rest) != before {
		t.Error("the users, the payments or the settings changed")
	}
	settled := w.after()
	w.begin()
	if !w.round(false) {
		t.Error("the move is not over for a panel that starts again")
	}
	for table, rows := range w.after() {
		if rows != settled[table] {
			t.Errorf("a panel that starts again writes to %s", table)
		}
	}
}

// restoredWorld is the panel of dump after the update of its schema. made of it are the keys of the providers.
func restoredWorld(t *testing.T, dump string) *stateWorld {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	fixture, err := storetest.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fixture.Close() })
	dsn, err := testdb.DSN(ctx, fixture.DB)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("the DSN of the tests is no URL")
	}
	query := u.Query()
	query.Del("search_path")
	u.RawQuery = query.Encode()
	// Its words may quote the rows, so nobody hears them.
	if err := exec.CommandContext(ctx, "pg_restore", "--dbname="+u.String(), "--clean", "--if-exists", "--exit-on-error", "--no-owner", "--no-acl", dump).Run(); err != nil {
		t.Fatalf("pg_restore: %v", err)
	}
	res, err := store.Migrate(ctx, u.String(), dir)
	if err != nil {
		t.Fatalf("the update of the schema: %s", codeOf(err))
	}
	st, err := store.OpenMigrated(ctx, u.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := stateWorldOn(moveWorldOn(settingsWorldOn(t, st)), map[string]string{})
	w.begin()
	w.noteKeys()
	t.Logf("schema %d, now %d; %s", res.Before, res.After, w.text(`SELECT concat_ws(', ', (SELECT count(*) FROM users) || ' users', (SELECT count(*) FROM payments) || ' payments',
		(SELECT count(*) FROM addon_grants) || ' grants', (SELECT count(*) FROM settings WHERE starts_with(key, 'addon.')) || ' settings of adapters',
		(SELECT count(*) FROM addon_kv) || ' keys of KV', (SELECT count(*) FROM webhook_endpoints) || ' webhooks', (SELECT count(*) FROM api_keys) || ' keys of the API')`))
	return w
}

// codeOf is what PostgreSQL calls the error, whose words may quote a row.
func codeOf(err error) string {
	var refused *pgconn.PgError
	if errors.As(err, &refused) {
		return fmt.Sprintf("%s of %s %s", refused.Code, refused.TableName, refused.ConstraintName)
	}
	return fmt.Sprintf("%T", err)
}

// noteKeys has leaks look for what the official adapters kept as secrets.
func (w *stateWorld) noteKeys() {
	w.t.Helper()
	for _, o := range officials {
		var c billing.AddonConfig
		if len(o.Secrets) == 0 || json.Unmarshal([]byte(w.kept(o.ID)), &c) != nil {
			continue
		}
		for _, name := range o.Secrets {
			if key, _ := c.Values[name].(string); key != "" {
				w.made[o.ID+"_"+name] = key
			}
		}
	}
}

// planOfTraces brings the official addons over that left something, installs the bot where there was none, and
// stops the rest but for the last, which the host does not know.
func (w *stateWorld) planOfTraces() Plan {
	w.t.Helper()
	ids, err := w.mover.Traces(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	var adopt, install []string
	var stop []PlanStop
	for _, id := range ids {
		if slices.ContainsFunc(officials, func(o Official) bool { return o.ID == id }) {
			adopt = append(adopt, id)
		} else if id != "move-probe" {
			stop = append(stop, PlanStop{IID: id, Protocol: 2, Kind: "generic"})
		}
	}
	if !slices.Contains(adopt, "telegram") {
		install = append(install, "telegram")
	}
	return w.planOf('a', adopt, install, stop...)
}

// count is how many rows a statement wrote.
func (w *stateWorld) count(statement string) int {
	w.t.Helper()
	res, err := w.st.DB.ExecContext(w.t.Context(), statement)
	if err != nil {
		w.t.Fatal(codeOf(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		w.t.Fatal(err)
	}
	return int(n)
}

// A KV as big as one may be holds nobody up: the host has its mark before it is searched, the panel answers
// meanwhile, and its memory does not grow with the KV.
func TestAMoveWithABigKV(t *testing.T) {
	if os.Getenv(bigKVVar) == "" {
		t.Skip(bigKVVar + " is not set")
	}
	const keys, size, memoryMax, answerMax = 100_000, 256 << 20, 100 << 20, time.Second
	w := newStateWorld(t, 98, "shop.sql", "registry.sql")
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at)
		SELECT 'subs', 'order:' || n, convert_to(rpad('{"id": "' || md5(n::TEXT) || '", "key": "' || CASE WHEN n % 1000 = 0 THEN '` + w.made["api_key"] + `' ELSE 'none' END || '", "text": "',
			` + strconv.Itoa(size/keys-2) + `, 'an order of the shop, ') || '"}', 'UTF8'), 1, 1 FROM generate_series(1, ` + strconv.Itoa(keys) + `) n`)
	w.host(w.planOf('a', []string{"telegram", "yookassa"}, nil, PlanStop{IID: "subs", Protocol: 2, Kind: "bot"}))
	began, marked := time.Now(), time.Duration(0)
	w.at = func(what string) {
		if what == "wake done" {
			marked = time.Since(began)
			want(t, "the big KV searched before the mark", w.text(`SELECT (kv_scanned_at IS NOT NULL)::TEXT FROM addon_migrations WHERE iid = 'subs'`), "false")
		}
	}
	watch := w.watched(func() {
		if !w.round(false) {
			t.Error("the move is not over")
		}
	})
	t.Logf("%s in all, the mark after %s; the longest answer took %s of %d; the memory grew by %d MiB at most",
		time.Since(began).Round(time.Millisecond), marked.Round(time.Millisecond), watch.longest.Round(time.Millisecond), watch.answers, watch.grown>>20)
	if watch.grown > memoryMax || watch.longest > answerMax {
		t.Errorf("the memory grew by %d bytes, an answer took %s", watch.grown, watch.longest)
	}
	want(t, "the keys of the API found", w.text(`SELECT count::TEXT FROM addon_found_credentials WHERE iid = 'subs' AND kind = 'api_key'`), strconv.Itoa(keys/1000+3))
	if strings.Contains(w.text(`SELECT string_agg(convert_from(value, 'UTF8'), '') FROM addon_kv WHERE addon_id = 'subs' AND key LIKE 'order:%000'`), "mk_") {
		t.Error("a key of the API is left in the KV")
	}
}

// watch is how the panel did while something went on.
type watch struct {
	grown   uint64 // its memory, at most
	longest time.Duration
	answers int
}

// watched asks for the summary of the move again and again while do runs.
func (w *stateWorld) watched(do func()) watch {
	w.t.Helper()
	var seen watch
	var memory runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memory)
	base, desk := memory.HeapAlloc, NewDesk(w.mover, w.r)
	ctx, stop := context.WithCancel(w.t.Context())
	over := make(chan struct{})
	go func() {
		defer close(over)
		for tick := time.NewTicker(20 * time.Millisecond); ctx.Err() == nil; <-tick.C {
			asked := time.Now()
			if _, err := desk.Summary(ctx); err != nil && ctx.Err() == nil {
				w.t.Errorf("the summary meanwhile: %v", err)
			}
			seen.longest, seen.answers = max(seen.longest, time.Since(asked)), seen.answers+1
			runtime.ReadMemStats(&memory)
			seen.grown = max(seen.grown, memory.HeapAlloc-min(base, memory.HeapAlloc))
		}
	}()
	do()
	stop()
	<-over
	return seen
}
