package testdb_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/store/testdb"
)

func open(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := storetest.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func setting(t *testing.T, st *store.Store) string {
	t.Helper()
	var v string
	if err := st.DB.QueryRowContext(t.Context(), "SELECT COALESCE((SELECT value FROM settings WHERE key = 'seen'), '')").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// server is a connection to the database the tests are pointed at, beside those of the fixtures.
func server(t *testing.T) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(t.Context(), os.Getenv("MIKAN_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

func isThere(t *testing.T, c *pgx.Conn, name string) bool {
	t.Helper()
	var there bool
	if err := c.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)", name).Scan(&there); err != nil {
		t.Fatal(err)
	}
	return there
}

// A fixture has nothing of another one's, the same directory is the same data as long as the store
// is open, and the end of it leaves no database behind, whoever is still connected to it.
func TestFixturesAreApart(t *testing.T) {
	dir := t.TempDir()
	one, two := open(t, dir), open(t, t.TempDir())
	defer two.Close()
	if err := one.Q.SetSetting(t.Context(), db.SetSettingParams{Key: "seen", Value: "1"}); err != nil {
		t.Fatal(err)
	}
	if v := setting(t, two); v != "" {
		t.Errorf("another fixture has %q of the first one", v)
	}
	dsn, err := testdb.DSN(t.Context(), one.DB)
	if err != nil {
		t.Fatal(err)
	}
	beside, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer beside.Close(context.Background())
	var name, seen string
	if err := beside.QueryRow(t.Context(), "SELECT current_database(), value FROM settings WHERE key = 'seen'").Scan(&name, &seen); err != nil || seen != "1" {
		t.Fatalf("the DSN leads to %q with %q: %v", name, seen, err)
	}
	again := open(t, dir)
	if v := setting(t, again); v != "1" {
		t.Errorf("the same directory has %q", v)
	}
	if err := again.DB.Close(); err != nil {
		t.Fatal(err)
	}
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}
	if isThere(t, server(t), name) {
		t.Errorf("%s is there after its store closed", name)
	}
}

// The databases of a process that is gone go with the next one, and those of a process at work stay.
func TestNextProcessSweeps(t *testing.T) {
	const gone, atWork = "mikan_test_00000000000000aa", "mikan_test_00000000000000bb"
	c := server(t)
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := c.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{gone, gone + "_00000000000000cc", atWork, "mikan_test_kept"}
	for _, name := range names {
		run("DROP DATABASE IF EXISTS " + name)
		run("CREATE DATABASE " + name)
		t.Cleanup(func() { _, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name) })
	}
	run("SELECT pg_advisory_lock(hashtextextended('00000000000000bb', 0))")
	if err := testdb.Sweep(t.Context(), server(t)); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		if there, want := isThere(t, c, name), i >= 2; there != want {
			t.Errorf("%s is there: %v, want %v", name, there, want)
		}
	}
}
