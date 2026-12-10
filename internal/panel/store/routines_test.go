package store

import (
	"context"
	"testing"
)

// The routines are the binary's: a schema that lacks them (a restore never takes them from its
// archive) gets them at its next migration, the version moves again, and a second run makes no
// trigger twice.
func TestRoutinesComeBackWithTheMigrations(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	missing := func() []string {
		t.Helper()
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		have, err := schemaTriggers(ctx, tx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range Routines() {
			if r.Kind == "TRIGGER" && !have[r.Table+"."+r.Name] {
				out = append(out, r.Name)
			}
		}
		return out
	}
	if m := missing(); len(m) != 0 {
		t.Fatalf("a migrated schema lacks %v", m)
	}
	for _, q := range []string{"DROP FUNCTION sub_conn_bump() CASCADE", "DROP FUNCTION sub_conn_user_bump() CASCADE",
		"DROP FUNCTION sub_conn_term(bigint) CASCADE", "DROP FUNCTION sub_conn_move()"} {
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if m := missing(); len(m) == 0 {
		t.Fatal("the triggers outlived their function")
	}
	// The second run finds every trigger made: making one again would fail.
	for range 2 {
		if err := migrateUp(ctx, s.DB, postgresFS); err != nil {
			t.Fatal(err)
		}
		if m := missing(); len(m) != 0 {
			t.Fatalf("the migrations left out %v", m)
		}
	}
	before, err := s.Q.GetSubConnVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO nodes(id,name,address,created_at,updated_at) VALUES(7,'n','198.51.100.7:40000',1,1)"); err != nil {
		t.Fatal(err)
	}
	if after, err := s.Q.GetSubConnVersion(ctx); err != nil || after <= before {
		t.Fatalf("the version stays at %d after a new node: %d %v", before, after, err)
	}
}
