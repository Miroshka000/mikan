package store

import (
	"context"
	"database/sql"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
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
	s := openAtVersion(t, addonsV3Version-1)
	before := schemaSnapshot(t, s.DB)

	err := migrateUp(ctx, s.DB, withLastStatement(t, addonsV3Migration, "SELECT 1 / 0;"))
	if err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("migrate with a failing 0105: %v, want the failure of its last statement", err)
	}
	if v := schemaVersionOf(t, s.DB); v != addonsV3Version-1 {
		t.Fatalf("version after the failure: %d, want %d", v, addonsV3Version-1)
	}
	assertSameSchema(t, "after the failure", schemaSnapshot(t, s.DB), before)
}

// 0105 goes down to the schema of 0104 exactly and up again to the same schema as before.
func TestAddonsV3MigrationGoesDownAndUp(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion(t, addonsV3Version-1)
	previous := schemaSnapshot(t, s.DB)
	p, err := postgresProvider(ctx, s.DB, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, addonsV3Version); err != nil {
		t.Fatal(err)
	}
	migrated := schemaSnapshot(t, s.DB)
	if !slices.ContainsFunc(migrated, func(line string) bool { return strings.HasPrefix(line, "column addon_installs.") }) {
		t.Fatal("0105 made no addon_installs")
	}
	if _, err := p.DownTo(ctx, addonsV3Version-1); err != nil {
		t.Fatal(err)
	}
	assertSameSchema(t, "down", schemaSnapshot(t, s.DB), previous)
	if _, err := p.UpTo(ctx, addonsV3Version); err != nil {
		t.Fatal(err)
	}
	assertSameSchema(t, "up again", schemaSnapshot(t, s.DB), migrated)
}

// openAtVersion is a fresh schema migrated up to version alone: OpenTest's schema emptied and
// migrated anew.
func openAtVersion(t *testing.T, version int64) *Store {
	t.Helper()
	ctx := context.Background()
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

func schemaVersionOf(t *testing.T, conn *sql.DB) int64 {
	t.Helper()
	p, err := postgresProvider(context.Background(), conn, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.GetDBVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// schemaSnapshot is the current schema's columns, indexes and constraints, a line each, in
// order.
func schemaSnapshot(t *testing.T, conn *sql.DB) []string {
	t.Helper()
	return queryLines(t, conn, `
		SELECT 'column ' || table_name || '.' || column_name || ' ' || data_type || ' ' || is_nullable || ' ' || coalesce(column_default, '')
		FROM information_schema.columns WHERE table_schema = current_schema()
		UNION ALL
		SELECT 'index ' || tablename || '.' || indexname || ' ' || indexdef FROM pg_indexes WHERE schemaname = current_schema()
		UNION ALL
		SELECT 'constraint ' || c.conrelid::regclass::text || '.' || c.conname || ' ' || pg_get_constraintdef(c.oid)
		FROM pg_constraint c WHERE c.connamespace = current_schema()::regnamespace
		ORDER BY 1`)
}

// queryLines is the one column of text query gives, a line a row.
func queryLines(t *testing.T, conn *sql.DB, query string) []string {
	t.Helper()
	rows, err := conn.QueryContext(context.Background(), query)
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
