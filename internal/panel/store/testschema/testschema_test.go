package testschema_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/store/testschema"
)

// mostLocks is what one statement of a drop may hold: ten fixtures dropped at once leave the other
// tests half of the locks a PostgreSQL of default settings has.
const mostLocks = 700

// The drop of a fixture leaves nothing of it, and no statement of it takes so many locks that the
// tests beside it run out of them.
func TestDropHoldsFewLocks(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var schema string
	if err := st.DB.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	c, err := pgx.Connect(ctx, os.Getenv("MIKAN_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	statements, err := testschema.Statements(ctx, c, schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range statements {
		if held := locksOf(t, c, sql); held > mostLocks {
			t.Errorf("%d locks, want %d at most: %s", held, mostLocks, sql)
		}
	}
	var there bool
	if err := c.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_namespace WHERE nspname = $1)", schema).Scan(&there); err != nil || there {
		t.Errorf("the schema is there after its drop: %v %v", there, err)
	}
}

// locksOf commits sql and gives the number of locks it held by then.
func locksOf(t *testing.T, c *pgx.Conn, sql string) int {
	t.Helper()
	ctx := context.Background()
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // committed below, or rolled back here
	if _, err := tx.Exec(ctx, sql); err != nil {
		t.Fatal(err)
	}
	var held int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE pid = pg_backend_pid()").Scan(&held); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return held
}
