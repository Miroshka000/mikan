package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// updatedFrom are the schemas servers come to this binary with: of 0.5.0.4, 0.5.1.0, 0.5.2.0 and
// 0.5.3.1, and the one before the addons v3.
var updatedFrom = []int64{15, 31, 52, 98, 104}

// An update migrates a live database from the release it is on, however far behind, and leaves
// it as it was wherever it fails: in the first migration, one in the middle or the last, in the
// one written in Go or in the routines after them, by a statement the server refuses or by a
// connection that breaks. The release before then starts on its own schema again, and the next
// attempt goes through, to what the migrations make one by one.
func TestUpdateMigratesWholeOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	for _, from := range updatedFrom {
		t.Run(fmt.Sprintf("from %04d", from), func(t *testing.T) {
			s := serverOn(t, from)
			before := databaseSnapshot(t, s.DB)
			for _, f := range updateFaults(t, s.DB, from) {
				err := migrateUp(ctx, s.DB, f.migrations)
				if err == nil {
					t.Fatalf("%s: no error", f.name)
				}
				if !strings.Contains(err.Error(), f.want) {
					t.Errorf("%s: %v, want an error with %q", f.name, err, f.want)
				}
				assertSameSchema(t, f.name, databaseSnapshot(t, s.DB), before)
				previousReleaseStarts(t, s.DB, from)
				waitMigrationsFree(t, s.DB, f.name)
				if t.Failed() {
					t.FailNow() // what follows would fail on what this one left
				}
			}

			if err := migrateUp(ctx, s.DB, postgresFS); err != nil {
				t.Fatal("the attempt after the failures:", err)
			}
			byOne := serverOn(t, from)
			migrateOneByOne(t, byOne.DB)
			assertSameSchema(t, "beside the migrations one by one", withoutClock(databaseSnapshot(t, s.DB)), withoutClock(databaseSnapshot(t, byOne.DB)))
		})
	}
}

// The installer goes by what Migrate reports (schema_change in installer/src/update.rs): the
// versions before and after the whole update, and an error only while the schema is the old one.
func TestMigrateReportsTheWholeUpdate(t *testing.T) {
	ctx := context.Background()
	const from = 98
	s := serverOn(t, from)
	dsn, dir := fixtureDSN(t, s), t.TempDir()
	latest, err := LatestMigration(ctx, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	execAll(t, s, "CREATE TABLE addon_manifests (id BIGINT)") // in the way of the last migration
	if _, err := Migrate(ctx, dsn, dir); err == nil {
		t.Fatal("migrated over a table in the way")
	}
	if v := schemaVersionOf(t, s.DB); v != from {
		t.Fatalf("a failed update left the schema at %d, not at %d", v, from)
	}
	execAll(t, s, "DROP TABLE addon_manifests")
	for _, want := range []MigrateResult{{Before: from, After: latest}, {Before: latest, After: latest}} {
		if got, err := Migrate(ctx, dsn, dir); err != nil || got != want {
			t.Fatalf("Migrate: %+v %v, want %+v", got, err, want)
		}
		if v := schemaVersionOf(t, s.DB); v != want.After {
			t.Fatalf("reported %d, the schema is at %d", want.After, v)
		}
	}
}

// The migrations' lock is held until the transaction is committed, not until goose is done: the
// next process would find the schema of before and migrate it once more.
func TestMigrationsKeepTheirLockUntilTheCommit(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(t, addonsV3Version-1)
	err := inMigrationTx(ctx, s.DB, func(db *sql.DB) error {
		p, err := newProvider(ctx, db, postgresFS)
		if err != nil {
			return err
		}
		if _, err := p.Up(ctx); err != nil {
			return err
		}
		if migrationsFree(t, s.DB) {
			t.Error("another process could migrate before the commit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !migrationsFree(t, s.DB) {
		t.Error("the lock outlives the update")
	}
}

// What migrates gets the one connection its transaction is on, as often as it asks, and no other:
// a change made on that one would stay when the update fails. It is refused at once, not kept
// waiting for the first to come back.
func TestMigrationsHaveOneConnection(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = inMigrationTx(ctx, s.DB, func(db *sql.DB) error {
		backends := map[int]bool{}
		for range 3 {
			var pid int
			if err := db.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
				return err
			}
			backends[pid] = true
		}
		if len(backends) != 1 {
			t.Errorf("the migrations ran on %d connections", len(backends))
		}
		c, err := db.Conn(ctx)
		if err != nil {
			return err
		}
		defer c.Close()
		if other, err := db.Conn(ctx); err == nil {
			other.Close()
			t.Error("a second connection beside the transaction's")
		}
		if tx, err := c.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}); err == nil {
			tx.Rollback()
			t.Error("a migration got an isolation level the transaction does not have")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A panel told to stop in the middle of an update (SIGTERM cancels the context) leaves the schema
// as it was, wherever the update is.
func TestCanceledUpdateIsUndone(t *testing.T) {
	s, err := OpenTest(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const halfway = "CREATE TABLE halfway (id BIGINT)"
	for name, migrate := range map[string]func(ctx context.Context, cancel func(), db *sql.DB) error{
		"between two statements": func(ctx context.Context, cancel func(), db *sql.DB) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, halfway); err != nil {
				return err
			}
			cancel()
			_, err = tx.ExecContext(ctx, "SELECT 1")
			return err
		},
		"in a statement": func(ctx context.Context, cancel func(), db *sql.DB) error {
			time.AfterFunc(200*time.Millisecond, cancel)
			_, err := db.ExecContext(ctx, halfway+"; SELECT pg_sleep(60)")
			return err
		},
		"before the commit": func(ctx context.Context, cancel func(), db *sql.DB) error {
			_, err := db.ExecContext(ctx, halfway)
			cancel()
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := inMigrationTx(ctx, s.DB, func(db *sql.DB) error { return migrate(ctx, cancel, db) })
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("a canceled update: %v", err)
			}
			waitMigrationsFree(t, s.DB, name)
			if tableExists(t, s, "halfway") {
				t.Error("a canceled update left its table")
			}
		})
	}
}

// A process killed in the middle of a long statement, as the installer does with an update past
// its limit, tells the server nothing. The server notices in seconds all the same and undoes the
// update: the release before, which waits for the migrations' lock, starts.
func TestKilledUpdateIsUndoneSoon(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(t, addonsV3Version-1)
	before := databaseSnapshot(t, s.DB)
	process := newKillable(t, fixtureDSN(t, s))
	schema := queryLines(t, s.DB, "SELECT current_schema()")[0]
	migrations := withLastStatement(t, addonsV3Migration, "SELECT pg_sleep(600) AS "+schema+";")
	ended := make(chan error, 1)
	go func() { ended <- migrateUp(ctx, process.db, migrations) }()
	for running := false; !running; time.Sleep(50 * time.Millisecond) {
		select {
		case err := <-ended:
			t.Fatal("ended before it was killed:", err)
		default:
			running = queryLines(t, s.DB, "SELECT count(*)::text FROM pg_stat_activity WHERE query LIKE 'SELECT pg_sleep%"+schema+"%'")[0] == "1"
		}
	}
	process.kill()
	if err := <-ended; err == nil {
		t.Fatal("a killed update reports no error")
	}
	waitMigrationsFree(t, s.DB, "the process killed")
	assertSameSchema(t, "the process killed", databaseSnapshot(t, s.DB), before)
}

// killable is a pool of connections that can go the way a killed process's do: closed without a
// word to the server, and no new one to cancel what it runs.
type killable struct {
	db   *sql.DB
	mu   sync.Mutex
	open []net.Conn
	dead bool
}

func newKillable(t *testing.T, dsn string) *killable {
	t.Helper()
	cfg, err := ParseDatabaseURL(dsn)
	if err != nil {
		t.Fatal(err)
	}
	k := &killable{}
	dial := cfg.DialFunc
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.dead {
			return nil, errors.New("the process is killed")
		}
		c, err := dial(ctx, network, addr)
		if err == nil {
			k.open = append(k.open, c)
		}
		return c, err
	}
	k.db = stdlib.OpenDB(*cfg)
	t.Cleanup(func() { k.db.Close() })
	return k
}

func (k *killable) kill() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dead = true
	for _, c := range k.open {
		c.Close()
	}
}

// updateFault is an update that fails: the migrations as they come, but for a statement added to
// one of them, and what its error has to name.
type updateFault struct {
	name       string
	migrations fs.FS
	want       string
}

// updateFaults are the failures of an update from version.
func updateFaults(t *testing.T, conn *sql.DB, from int64) []updateFault {
	t.Helper()
	const (
		refused = "SELECT 1 / 0;"
		broken  = "SELECT pg_terminate_backend(pg_backend_pid());"
	)
	files := migrationsAfter(t, conn, from)
	last := files[len(files)-1]
	var faults []updateFault
	for _, m := range slices.Compact([]*goose.Source{files[0], files[len(files)/2], last}) {
		at := fmt.Sprintf("PostgreSQL migration %d ", m.Version)
		faults = append(faults,
			updateFault{m.Path + " refused", withLastStatement(t, m.Path, refused), at},
			updateFault{m.Path + " cut off", withLastStatement(t, m.Path, broken), at})
	}
	if from < hostsMigration().Version {
		faults = append(faults, updateFault{"the migration in Go",
			withLastStatement(t, "0063_inbound_hosts.sql", "ALTER TABLE inbound_hosts RENAME TO hosts_elsewhere;"), "PostgreSQL migration 64 "})
	}
	return append(faults,
		// A function of the routines' name that returns something else is not replaced.
		updateFault{"the routines refused", withLastStatement(t, last.Path, `DROP FUNCTION IF EXISTS sub_conn_term(bigint) CASCADE;
CREATE FUNCTION sub_conn_term(ends bigint) RETURNS text LANGUAGE sql AS 'SELECT NULL::text';`), "PostgreSQL function sub_conn_term(bigint)"},
		// The routines move the connections' version when they made a trigger: this one's writer
		// loses its connection.
		updateFault{"the routines cut off", withLastStatement(t, last.Path, `-- +goose StatementBegin
CREATE FUNCTION cut_off() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_terminate_backend(pg_backend_pid());
  RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER cut_off BEFORE UPDATE ON sub_conn_version FOR EACH ROW EXECUTE FUNCTION cut_off();
DROP TRIGGER IF EXISTS nodes_conn ON nodes;`), "PostgreSQL connections' version"})
}

// migrationsAfter are the migrations in SQL an update from version applies.
func migrationsAfter(t *testing.T, conn *sql.DB, version int64) []*goose.Source {
	t.Helper()
	p, err := postgresProvider(context.Background(), conn, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(p.ListSources(), func(m *goose.Source) bool { return m.Version <= version || m.Type != goose.TypeSQL })
}

// migrateOneByOne is the update with each migration committed on its own and the routines after
// them.
func migrateOneByOne(t *testing.T, conn *sql.DB) {
	t.Helper()
	ctx := context.Background()
	p, err := postgresProvider(ctx, conn, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = p.UpByOne(ctx)
	}
	if !errors.Is(err, goose.ErrNoNextVersion) {
		t.Fatal(err)
	}
	if err := installRoutines(ctx, conn); err != nil {
		t.Fatal(err)
	}
}

// previousReleaseStarts checks what a panel does first with its database, for the release whose
// last migration is version: it refuses a schema newer than its migrations and applies the ones
// that are missing.
func previousReleaseStarts(t *testing.T, conn *sql.DB, version int64) {
	t.Helper()
	ctx := context.Background()
	own := fstest.MapFS{}
	for path, file := range migrationFiles(t) {
		if path < fmt.Sprintf("%04d", version+1) {
			own[path] = file
		}
	}
	var written []*goose.Migration
	for _, m := range goMigrations() {
		if m.Version <= version {
			written = append(written, m)
		}
	}
	p, err := goose.NewProvider(goose.DialectPostgres, conn, own, goose.WithGoMigrations(written...))
	if err != nil {
		t.Fatal(err)
	}
	current, target, err := p.GetVersions(ctx)
	if err != nil || current != target {
		t.Fatalf("the release before finds the schema at %d, its own is %d: %v", current, target, err)
	}
	if pending, err := p.HasPending(ctx); err != nil || pending {
		t.Fatalf("the release before has migrations to apply: %v %v", pending, err)
	}
}

// waitMigrationsFree waits for the migrations' lock to be free: at once after an update that
// failed, as soon as the server is done with a connection that broke.
func waitMigrationsFree(t *testing.T, conn *sql.DB, when string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !migrationsFree(t, conn); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: the migrations' lock is still held", when)
		}
	}
}

// migrationsFree tells whether a process could take the migrations' lock now.
func migrationsFree(t *testing.T, conn *sql.DB) bool {
	t.Helper()
	ctx := context.Background()
	_, id, err := schemaLock(ctx, conn, "goose")
	if err != nil {
		t.Fatal(err)
	}
	var free bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock($1)", id).Scan(&free); err != nil {
		t.Fatal(err)
	}
	return free
}

// The rows of a server at work, as the release of each schema wrote them: what the later
// migrations rewrite, move and count is among them.
var serverRows = []struct {
	version int64
	rows    string
}{
	{15, `INSERT INTO admins (username, password_hash, created_at) VALUES ('owner', 'hash', 1);
INSERT INTO nodes (id, public_host, created_at, updated_at) VALUES (1, 'panel.example.com', 1, 1);
INSERT INTO nodes (name, address, sort, created_at, updated_at) VALUES ('de', '198.51.100.7:40000', 2, 1, 1);
INSERT INTO settings (key, value) VALUES ('domain', '"panel.example.com"'), ('sub_template', '"proxies: []"');
INSERT INTO traffic_pools (name, created_at) VALUES ('lte', 1), ('spare', 1);
INSERT INTO inbounds (node_id, name, preset, port, settings, config, pool_id, created_at, updated_at) VALUES
  (1, 'reality', 'custom', '443', '{}', E'type: vless\nreality-config:\n    dest: example.com:443\n    max-time-difference: 60000000\n', NULL, 1, 1),
  (2, 'cdn', 'custom', '8443', '{}', E'type: vmess\nws-path: /ws\nmikan:\n    client:\n        server: cdn.example.com\n        port: 443\n', 1, 1, 1);
INSERT INTO tariffs (name, duration_days, device_limit, price_rub, created_at) VALUES ('month', 30, 3, 30000, 1);
INSERT INTO tariff_pools (tariff_id, pool_id, traffic_limit) VALUES (1, 1, 1073741824);
INSERT INTO users (name, tariff_id, device_limit, period_start, unbound_at, sub_token, created_at, updated_at) VALUES
  ('ivan', 1, 3, 1, 5, 'token-1', 1, 1), ('olga', NULL, NULL, 1, 0, 'token-2', 1, 1);
INSERT INTO user_pools (user_id, pool_id, traffic_limit) VALUES (1, 1, 1073741824);
INSERT INTO payments (provider, payload, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at)
  VALUES ('yookassa', 'invoice-1', 77, 'new', 1, 1, 'month', 30000, 'RUB', 'applied', 1);
INSERT INTO traffic_daily (user_id, day, up, down) SELECT 1, day, 10, 20 FROM generate_series(1, 90) AS day;`},
	{31, `INSERT INTO addon_events (type, user_id, data, created_at) VALUES ('bot.payment', 1, '{}', 1), ('user.expired', 1, '{}', 2);
INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at) VALUES ('telegram', '1.0.0', '["bot"]', 1, 1);
INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('telegram', 'menu', 'x', 1, 1);`},
	{98, `UPDATE tariffs SET chosen_servers = 1;
INSERT INTO tariff_inbounds (tariff_id, inbound_id) VALUES (1, 1);
INSERT INTO server_sections (name, created_at) VALUES ('fast', 1);
UPDATE inbound_hosts SET section_id = 1 WHERE inbound_id = 2;`},
}

// serverOn is the database of a server that was installed on 0.5.0.4 and updated since, release
// by release, up to the one whose last migration is version.
func serverOn(t *testing.T, version int64) *Store {
	t.Helper()
	ctx := context.Background()
	s := openAtVersion(t, serverRows[0].version)
	p, err := postgresProvider(ctx, s.DB, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range serverRows {
		if at.version > version {
			break
		}
		if _, err := p.UpTo(ctx, at.version); err != nil {
			t.Fatal(err)
		}
		execAll(t, s, at.rows)
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	releaseRoutines(t, s, version)
	return s
}

// releaseRoutines makes the functions and triggers the release of version had: none before
// migration 0090, those that move the connections' version since, all of today's since 0100. A
// comment in the functions tells that release's from this binary's.
func releaseRoutines(t *testing.T, s *Store, version int64) {
	t.Helper()
	of0090 := []string{"sub_conn_move()", "sub_conn_bump()", "inbounds_conn_rows", "inbounds_conn", "inbound_hosts_conn", "nodes_conn_rows",
		"nodes_conn", "user_group_hosts_conn", "settings_conn_new", "settings_conn", "settings_conn_gone"}
	for _, r := range routines {
		if version >= 100 || version >= 90 && slices.Contains(of0090, r.Name) {
			execAll(t, s, strings.Replace(r.create, "$$\n", "$$\n-- of the release before\n", 1))
		}
	}
}

// databaseSnapshot is all a panel has in its schema, a line each: the columns, indexes and
// constraints (schemaSnapshot), the functions, the triggers and every row.
func databaseSnapshot(t *testing.T, conn *sql.DB) []string {
	t.Helper()
	lines := append(schemaSnapshot(t, conn), queryLines(t, conn, `
		SELECT 'function ' || pg_get_functiondef(oid) FROM pg_proc WHERE pronamespace = current_schema()::regnamespace
		UNION ALL
		SELECT 'trigger ' || pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		WHERE c.relnamespace = current_schema()::regnamespace AND NOT t.tgisinternal
		ORDER BY 1`)...)
	for _, table := range queryLines(t, conn, "SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY 1") {
		lines = append(lines, queryLines(t, conn, "SELECT 'row "+table+" ' || to_jsonb(r)::text FROM "+quote(table)+" AS r ORDER BY 1")...)
	}
	schema := queryLines(t, conn, "SELECT current_schema()")[0]
	for i, line := range lines {
		lines[i] = strings.ReplaceAll(line, schema+".", "")
	}
	return lines
}

// clocks are the values a migration takes from the clock, and the numbers goose gives its rows:
// a failed update uses up some of them, as PostgreSQL's sequences do not go back.
var clocks = regexp.MustCompile(`"(tstamp|created_at|updated_at|version)": ("[^"]*"|\d{10,})|(goose_db_version \{)"id": \d+`)

// withoutClock is a snapshot without the values that differ between two servers migrated the
// same.
func withoutClock(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = clocks.ReplaceAllString(line, "$3$1")
	}
	slices.Sort(out)
	return out
}

// jumpHazards are what a migration must not do in the transaction it shares with the others of
// an update: PostgreSQL refuses it there, or the migrations after it fail on what it left.
var jumpHazards = map[string]*regexp.Regexp{
	"goose's NO TRANSACTION":             regexp.MustCompile(`(?im)^\s*--\s*\+goose\s+NO\s+TRANSACTION`),
	"CONCURRENTLY":                       regexp.MustCompile(`(?i)\bCONCURRENTLY\b`),
	"ALTER TYPE ... ADD VALUE":           regexp.MustCompile(`(?i)\bADD\s+VALUE\b`),
	"a constraint checked at the commit": regexp.MustCompile(`(?i)\bINITIALLY\s+DEFERRED\b`),
	"a table dropped at the commit":      regexp.MustCompile(`(?i)\bON\s+COMMIT\b`),
	"a transaction of its own":           regexp.MustCompile(`(?i)(^|;)\s*(START\s+TRANSACTION|SAVEPOINT|RELEASE|(BEGIN|COMMIT|ROLLBACK|ABORT)(\s+(WORK|TRANSACTION|TO|AND|ISOLATION)\b[^;]*)?\s*(;|$))`),
	"a setting of the session":           regexp.MustCompile(`(?i)(^|;)\s*(SET|RESET|DISCARD)\s`),
}

// jumpHazard names the first of jumpHazards in a migration, "" for none.
func jumpHazard(migration string) string {
	code := regexp.MustCompile(`--[^\n]*`).ReplaceAllString(migration, "")
	for what, found := range jumpHazards {
		if found.MatchString(code) || strings.HasPrefix(what, "goose's") && found.MatchString(migration) {
			return what
		}
	}
	return ""
}

// All the migrations of an update run in one transaction, so none may be of the kind that
// cannot: such a one passes on a new schema of its own and fails, or commits half of it, on a
// server that is updated.
func TestMigrationsFitOneTransaction(t *testing.T) {
	for path, file := range migrationFiles(t) {
		if what := jumpHazard(string(file.Data)); what != "" {
			t.Errorf("%s has %s: it cannot share a transaction with the other migrations of an update", path, what)
		}
	}
	for _, m := range goMigrations() {
		if m.UpFnContext == nil || m.UpFnNoTxContext != nil {
			t.Errorf("migration %d in Go runs outside the transaction of an update: it needs RunTx", m.Version)
		}
	}
}

func TestJumpHazardsAreFound(t *testing.T) {
	for _, bad := range []string{
		"-- +goose NO TRANSACTION\n-- +goose Up\nCREATE TABLE a (id BIGINT);",
		"CREATE INDEX CONCURRENTLY a_id ON a (id);",
		"DROP INDEX concurrently a_id;",
		"ALTER TYPE mood ADD VALUE 'fine';",
		"ALTER TYPE mood\n  ADD  VALUE IF NOT EXISTS 'fine';",
		"ALTER TABLE a ADD FOREIGN KEY (b) REFERENCES b(id) DEFERRABLE INITIALLY DEFERRED;",
		"CREATE TEMP TABLE a (id BIGINT) ON COMMIT DROP;",
		"BEGIN;\nCREATE TABLE a (id BIGINT);\nCOMMIT;",
		"CREATE TABLE a (id BIGINT);\ncommit;",
		"CREATE TABLE a (id BIGINT); BEGIN ISOLATION LEVEL SERIALIZABLE;",
		"SAVEPOINT here;",
		"SET CONSTRAINTS ALL DEFERRED;",
		"SELECT 1;\n-- why\nSET LOCAL lock_timeout = '1s';",
	} {
		if jumpHazard(bad) == "" {
			t.Errorf("passes for a migration that shares its transaction:\n%s", bad)
		}
	}
	for _, good := range []string{
		"-- Not CONCURRENTLY: the panel is stopped.\nCREATE INDEX a_id ON a (id);",
		"UPDATE a\nSET b = 1\nWHERE c;",
		"ALTER TABLE a ADD UNIQUE (b) DEFERRABLE INITIALLY IMMEDIATE;",
		"ALTER TABLE a ADD FOREIGN KEY (b) REFERENCES b(id) ON DELETE SET NULL;",
		"DO $$\nBEGIN\n  UPDATE a SET b = 1;\n  BEGIN\n    DELETE FROM a;\n  END;\nEND $$;",
	} {
		if what := jumpHazard(good); what != "" {
			t.Errorf("%s found in\n%s", what, good)
		}
	}
}
