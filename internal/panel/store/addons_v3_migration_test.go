package store

import (
	"context"
	"database/sql"
	"io/fs"
	"math"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"mikan/internal/panel/store/db"
)

// The whole schema of the addons v3 release is migration 0105 (§16.6): one file, so one
// transaction.
const (
	addonsV3Migration = "0105_addons_v3.sql"
	addonsV3Version   = 105
)

// A failure inside 0105 leaves the schema of the release before it: goose's version stays at
// 0104 and no column, index or constraint of 0105 is left, so a rollback of the panel's update
// starts the release before on it (§16.6). The failing statement is the last of Up: everything
// else of 0105 has run when it fails.
func TestAddonsV3MigrationFailsWhole(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(ctx, t, addonsV3Version-1)
	before := schemaSnapshot(ctx, t, s.DB)

	err := migrateUp(ctx, s.DB, withLastStatement(t, addonsV3Migration, "SELECT 1 / 0;"))
	if err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("migrate with a failing 0105: %v, want the failure of its last statement", err)
	}
	if v := schemaVersionOf(ctx, t, s.DB); v != addonsV3Version-1 {
		t.Fatalf("version after the failure: %d, want %d", v, addonsV3Version-1)
	}
	assertSameSchema(t, "after the failure", schemaSnapshot(ctx, t, s.DB), before)
}

// 0105 goes down to the schema of 0104 exactly and up again to the same schema as before.
func TestAddonsV3MigrationGoesDownAndUp(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(ctx, t, addonsV3Version-1)
	previous := schemaSnapshot(ctx, t, s.DB)
	p, err := postgresProvider(ctx, s.DB, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, addonsV3Version); err != nil {
		t.Fatal(err)
	}
	migrated := schemaSnapshot(ctx, t, s.DB)
	if !slices.ContainsFunc(migrated, func(line string) bool { return strings.HasPrefix(line, "column addon_installs.") }) {
		t.Fatal("0105 made no addon_installs")
	}
	if _, err := p.DownTo(ctx, addonsV3Version-1); err != nil {
		t.Fatal(err)
	}
	assertSameSchema(t, "down", schemaSnapshot(ctx, t, s.DB), previous)
	if _, err := p.UpTo(ctx, addonsV3Version); err != nil {
		t.Fatal(err)
	}
	assertSameSchema(t, "up again", schemaSnapshot(ctx, t, s.DB), migrated)
}

// What the panel had before 0105 is as it was after it, up and down again: the webhooks, the keys of the
// API and the bot's updates that wait. The new columns say nothing of them: a key is good from any
// address, and no webhook is off for a reason of the panel's.
func TestAddonsV3MigrationKeepsTheData(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(ctx, t, addonsV3Version-1)
	for _, q := range []string{
		`INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`,
		`INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at, last_ip) VALUES (1, 'crm', 'mk_aaaa', 'a', 'full', 1, '127.0.0.1')`,
		`INSERT INTO webhook_endpoints (name, url, secret, events, enabled, allow_local, last_id, created_at, secret_at)
			VALUES ('crm', 'https://crm.example.com/hook', 'x', '{user.created}', false, true, 7, 1, 1)`,
		`INSERT INTO addon_updates (update_id, body, created_at) VALUES (5, '{"update_id": 5}', 1)`,
	} {
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const kept = `SELECT concat_ws('|', 'key', id, admin_id, name, prefix, hash, scope, created_at, last_ip) FROM api_keys
		UNION ALL SELECT concat_ws('|', 'webhook', id, name, url, secret, events, enabled, allow_local, last_id, created_at, secret_at) FROM webhook_endpoints
		UNION ALL SELECT concat_ws('|', 'update', update_id, body, created_at) FROM addon_updates ORDER BY 1`
	before := queryLines(ctx, t, s.DB, kept)
	if len(before) != 3 {
		t.Fatalf("the rows before 0105: %q", before)
	}
	p, err := postgresProvider(ctx, s.DB, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, addonsV3Version); err != nil {
		t.Fatal(err)
	}
	if after := queryLines(ctx, t, s.DB, kept); !slices.Equal(after, before) {
		t.Errorf("after 0105 %q, were %q", after, before)
	}
	added := queryLines(ctx, t, s.DB, `SELECT concat_ws('|', cardinality(k.allowed_cidrs), w.disabled_reason, w.disabled_iid) FROM api_keys k, webhook_endpoints w`)
	if !slices.Equal(added, []string{"0||"}) {
		t.Errorf("the new columns say %q", added)
	}
	// What an addon held meanwhile is nobody's below.
	for _, q := range []string{
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, created_at, updated_at) VALUES ('held', 'acme/held', 'community', 2, '1.0.0', '', 'catalog', 'running', 1, 1)`,
		`INSERT INTO addon_updates (update_id, body, created_at, holder_iid, tg_id, kind) VALUES (6, '{"update_id": 6}', 1, 'held', 555, 'message')`,
	} {
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := p.DownTo(ctx, addonsV3Version-1); err != nil {
		t.Fatal(err)
	}
	if after := queryLines(ctx, t, s.DB, kept); !slices.Equal(after, before) {
		t.Errorf("down again %q, were %q", after, before)
	}
}

// A subscription an addon made is the admin's to a panel that knows no such source.
func TestAddonsV3MigrationDownKeepsTheAddonsUsers(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(ctx, t, addonsV3Version)
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO users (name, sub_token, source, period_start, created_at, updated_at) VALUES ('a', 'a', 'addon', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	p, err := postgresProvider(ctx, s.DB, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, addonsV3Version-1); err != nil {
		t.Fatal(err)
	}
	if got := queryLines(ctx, t, s.DB, `SELECT source FROM users`); !slices.Equal(got, []string{"admin"}) {
		t.Errorf("the source is %q", got)
	}
}

// openAtVersion is a fresh schema migrated up to version alone: OpenTest's schema emptied and
// migrated anew.
func openAtVersion(ctx context.Context, t *testing.T, version int64) *Store {
	t.Helper()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var schema string
	if err := s.DB.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "DROP SCHEMA "+quote(schema)+" CASCADE; CREATE SCHEMA "+quote(schema)); err != nil {
		t.Fatal(err)
	}
	p, err := postgresProvider(ctx, s.DB, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	return s
}

// withLastStatement is the migrations with statement added at the end of file's Up.
func withLastStatement(t *testing.T, file, statement string) fs.FS {
	t.Helper()
	files := migrationFiles(t)
	up, down, found := strings.Cut(string(files[file].Data), "-- +goose Down")
	if !found {
		t.Fatalf("%s has no Down", file)
	}
	files[file].Data = []byte(up + statement + "\n\n-- +goose Down" + down)
	return files
}

// migrationFiles is a copy of the migrations in SQL for a test to change.
func migrationFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	err := fs.WalkDir(postgresFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(postgresFS, path)
		files[path] = &fstest.MapFile{Data: body}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func schemaVersionOf(ctx context.Context, t *testing.T, conn *sql.DB) int64 {
	t.Helper()
	p, err := postgresProvider(ctx, conn, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.GetDBVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// schemaSnapshot is the current schema's columns, indexes and constraints, a line each, in
// order.
func schemaSnapshot(ctx context.Context, t *testing.T, conn *sql.DB) []string {
	t.Helper()
	return queryLines(ctx, t, conn, `
		SELECT 'column ' || table_name || '.' || column_name || ' ' || data_type || ' ' || is_nullable || ' ' || coalesce(column_default, '') || ' ' || coalesce(collation_name, '')
		FROM information_schema.columns WHERE table_schema = current_schema()
		UNION ALL
		SELECT 'index ' || tablename || '.' || indexname || ' ' || indexdef FROM pg_indexes WHERE schemaname = current_schema()
		UNION ALL
		SELECT 'constraint ' || c.conrelid::regclass::text || '.' || c.conname || ' ' || pg_get_constraintdef(c.oid)
		FROM pg_constraint c WHERE c.connamespace = current_schema()::regnamespace
		ORDER BY 1`)
}

// queryLines is the one column of text query gives, a line a row.
func queryLines(ctx context.Context, t *testing.T, conn *sql.DB, query string) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// assertSameSchema reports the lines of got that want does not have and the other way round.
func assertSameSchema(t *testing.T, when string, got, want []string) {
	t.Helper()
	if slices.Equal(got, want) {
		return
	}
	for _, line := range got {
		if !slices.Contains(want, line) {
			t.Errorf("%s: extra %s", when, line)
		}
	}
	for _, line := range want {
		if !slices.Contains(got, line) {
			t.Errorf("%s: missing %s", when, line)
		}
	}
}

// The first round of notices after the update tells no old news: what had come to subscriptions
// without an account, of accounts that blocked the bot and of the kinds switched off is marked as
// told. What the release before still had to tell, and what is yet to come, is left.
func TestAddonsV3MigrationMarksOldNotices(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(ctx, t, addonsV3Version-1)
	now := time.Now().Unix()
	for _, stmt := range []string{
		`INSERT INTO users (id, name, sub_token, expires_at, period_start, created_at, updated_at)
			SELECT n, 'u' || n, 't' || n, $1::BIGINT - n * 60, 1, 1, 1 FROM generate_series(101, 10100) n`,
		// 1 has no account; 2 and 3 have one, 4 one that blocked the bot and was told of the traffic
		// before that; 5 waits for its first connection.
		`INSERT INTO users (id, name, sub_token, expires_at, traffic_limit, used_up, period_start, created_at, updated_at)
			SELECT n, 'u' || n, 't' || n, $1::BIGINT + CASE n WHEN 3 THEN 43200 ELSE 172800 END, 100, 100, 7, 1, 1 FROM generate_series(1, 5) n`,
		`INSERT INTO user_starts (user_id, frozen_at) SELECT 5, 86400 WHERE $1::BIGINT > 0`,
		`INSERT INTO tg_links (user_id, tg_id, created_at) SELECT n, 550 + n, $1::BIGINT FROM generate_series(2, 4) n`,
		`INSERT INTO tg_chats (tg_id, blocked, created_at, updated_at) VALUES (554, 1, $1::BIGINT, 1)`,
		`INSERT INTO tg_notices (user_id, kind, period, sent_at) VALUES (4, 'traffic_100', 7, $1::BIGINT)`,
		`INSERT INTO settings (key, value) SELECT 'tg_config', '{"lang":"ru","notify":{"expire_3d":false,"expire_1d":true}}' WHERE $1::BIGINT > 0`,
	} {
		if _, err := s.DB.ExecContext(ctx, stmt, now); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := migrateUp(ctx, s.DB, postgresFS); err != nil {
		t.Fatal(err)
	}
	left := queryLines(ctx, t, s.DB, `SELECT user_id || ' ' || kind || ' ' || period FROM tg_notices WHERE user_id < 100 ORDER BY 1`)
	if want := []string{"1 expire_3d", "1 traffic_100 7", "2 expire_3d", "4 expire_3d", "4 traffic_100 7"}; len(left) != len(want) ||
		slices.ContainsFunc(want, func(w string) bool {
			return !slices.ContainsFunc(left, func(l string) bool { return strings.HasPrefix(l, w) })
		}) {
		t.Errorf("marked as told: %q", left)
	}
	terms, err := s.Q.ListDueTermNotices(ctx, db.ListDueTermNoticesParams{Now: now, InADay: now + 86400, InThreeDays: now + 3*86400, AfterPeriod: now - 3*86400, AfterID: math.MaxInt64, Lim: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(terms) != 1 || terms[0].ID != 3 || terms[0].Kind != "expire_1d" {
		t.Errorf("terms due after the update: %d, %+v", len(terms), terms[:min(len(terms), 3)])
	}
	traffic, err := s.Q.ListDueTrafficNotices(ctx, db.ListDueTrafficNoticesParams{Now: now, Lim: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(traffic) != 2 || traffic[0].ID != 2 || traffic[1].ID != 3 {
		t.Errorf("traffic due after the update: %+v", traffic)
	}
}
