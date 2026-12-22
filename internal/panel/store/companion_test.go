package store

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/store/db"
)

// fellow is a companion that counts what it was told and what the action told it.
type fellow struct {
	begun, committed int
	told             int // by the action, in the attempt that runs now
	// commit is what it does in the transaction; nil: nothing.
	commit func(ctx context.Context, q *db.Queries) error
}

func (f *fellow) Begin() { f.begun++; f.told = 0 }

func (f *fellow) Commit(ctx context.Context, q *db.Queries) error {
	if f.commit == nil {
		return nil
	}
	return f.commit(ctx, q)
}

func (f *fellow) Committed() { f.committed++ }

// want fails unless f began begun times and was told of committed commits.
func (f *fellow) want(t *testing.T, begun, committed int) {
	t.Helper()
	if f.begun != begun || f.committed != committed {
		t.Fatalf("the companion began %d times and committed %d, want %d and %d", f.begun, f.committed, begun, committed)
	}
}

func openCompanionStore(t *testing.T) *Store {
	t.Helper()
	st, err := OpenTest(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func set(ctx context.Context, q *db.Queries, key string) error {
	return q.SetSetting(ctx, db.SetSettingParams{Key: key, Value: "v"})
}

// setting is what is kept under key, "" when nothing is.
func setting(t *testing.T, st *Store, key string) string {
	t.Helper()
	v, err := st.Q.GetSetting(context.Background(), key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return v
}

// The companion writes in the transaction of the action, Tx and TxRC alike: both are kept, and
// when the companion refuses, neither is and the call gets its error as it is.
func TestCompanionCommitsWithTheAction(t *testing.T) {
	st := openCompanionStore(t)
	refused := errors.New("refused")
	for name, tx := range map[string]func(context.Context, func(*db.Queries) error) error{"Tx": st.Tx, "TxRC": st.TxRC} {
		t.Run(name, func(t *testing.T) {
			var answer error
			c := &fellow{commit: func(ctx context.Context, q *db.Queries) error {
				return errors.Join(set(ctx, q, "companion "+name), answer)
			}}
			ctx := WithCompanion(context.Background(), c)

			answer = refused
			if err := tx(ctx, func(q *db.Queries) error { return set(ctx, q, "action "+name) }); !errors.Is(err, refused) {
				t.Fatalf("the refusal came back as %v", err)
			}
			c.want(t, 1, 0)
			if setting(t, st, "action "+name) != "" || setting(t, st, "companion "+name) != "" {
				t.Fatal("a refused action left something behind")
			}

			answer = nil
			if err := tx(ctx, func(q *db.Queries) error { return set(ctx, q, "action "+name) }); err != nil {
				t.Fatal(err)
			}
			c.want(t, 2, 1)
			if setting(t, st, "action "+name) == "" || setting(t, st, "companion "+name) == "" {
				t.Fatal("the action or its companion is not kept")
			}
		})
	}
}

// An action that fails never gets to the companion's Commit, and its next try in the same call
// (after the slots are topped up, on a row changed meanwhile) takes the companion along.
func TestCompanionWaitsForTheActionToSucceed(t *testing.T) {
	st := openCompanionStore(t)
	failed := errors.New("failed")
	commits := 0
	c := &fellow{commit: func(context.Context, *db.Queries) error { commits++; return nil }}
	ctx := WithCompanion(context.Background(), c)
	if err := st.Tx(ctx, func(*db.Queries) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	c.want(t, 1, 0)
	if commits != 0 {
		t.Fatal("Commit was called for an action that failed")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_ = st.Tx(ctx, func(*db.Queries) error { panic("boom") })
	}()
	c.want(t, 2, 0)
	if err := st.Tx(ctx, func(q *db.Queries) error { return set(ctx, q, "action") }); err != nil {
		t.Fatal(err)
	}
	c.want(t, 3, 1)
	if commits != 1 {
		t.Fatalf("Commit was called %d times, want once", commits)
	}
}

// Only the first transaction of a call to commit is its action: what the call writes after it
// (a refund, a message told as sent) goes without the companion.
func TestCompanionLeavesAfterTheFirstCommit(t *testing.T) {
	st := openCompanionStore(t)
	c := &fellow{commit: func(ctx context.Context, q *db.Queries) error { return set(ctx, q, "companion") }}
	ctx := WithCompanion(context.Background(), c)
	if err := st.Tx(ctx, func(q *db.Queries) error { return set(ctx, q, "action") }); err != nil {
		t.Fatal(err)
	}
	c.commit = func(context.Context, *db.Queries) error { return errors.New("called again") }
	if err := st.TxRC(ctx, func(q *db.Queries) error { return set(ctx, q, "after") }); err != nil {
		t.Fatal(err)
	}
	c.want(t, 1, 1)
}

// A transaction that is not the action goes on WithoutCompanion, and leaves the companion to
// the action after it.
func TestWithoutCompanionLeavesItToTheAction(t *testing.T) {
	st := openCompanionStore(t)
	c := &fellow{}
	ctx := WithCompanion(context.Background(), c)
	if err := st.TxRC(WithoutCompanion(ctx), func(q *db.Queries) error { return set(ctx, q, "slots") }); err != nil {
		t.Fatal(err)
	}
	c.want(t, 0, 0)
	if err := st.Tx(ctx, func(q *db.Queries) error { return set(ctx, q, "action") }); err != nil {
		t.Fatal(err)
	}
	c.want(t, 1, 1)
}

// One transaction at a time has the companion: one opened inside another's callback commits
// first and must not pass for the action.
func TestCompanionStaysWithTheOuterTransaction(t *testing.T) {
	st := openCompanionStore(t)
	var c *fellow
	c = &fellow{commit: func(context.Context, *db.Queries) error {
		if setting(t, st, "inner") == "" {
			t.Error("the companion went with the inner transaction")
		}
		return nil
	}}
	ctx := WithCompanion(context.Background(), c)
	err := st.TxRC(ctx, func(q *db.Queries) error {
		if err := st.TxRC(ctx, func(in *db.Queries) error { return set(ctx, in, "inner") }); err != nil {
			return err
		}
		c.want(t, 1, 0)
		return set(ctx, q, "outer")
	})
	if err != nil {
		t.Fatal(err)
	}
	c.want(t, 1, 1)
}

// A transaction that fails at COMMIT itself was no action: the companion is not told of one.
func TestCompanionIsNotToldOfAFailedCommit(t *testing.T) {
	st := openCompanionStore(t)
	call, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The client leaves between the companion's writing and COMMIT.
	c := &fellow{commit: func(ctx context.Context, q *db.Queries) error { defer cancel(); return set(ctx, q, "companion") }}
	ctx := WithCompanion(call, c)
	if err := st.Tx(ctx, func(q *db.Queries) error { return set(ctx, q, "action") }); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	c.want(t, 1, 0)
	if setting(t, st, "action") != "" || setting(t, st, "companion") != "" {
		t.Fatal("a transaction that did not commit left something behind")
	}
}

// Two calls that each read what the other writes: PostgreSQL lets one commit and fails the
// other at its COMMIT, after its companion wrote. The action runs again, the companion starts
// its account over and is told of one commit.
func TestCompanionStartsOverOnASerializationConflict(t *testing.T) {
	ctx := context.Background()
	st := openCompanionStore(t)
	for _, k := range []string{"a", "b"} {
		if err := st.Q.SetSetting(ctx, db.SetSettingParams{Key: k, Value: "0"}); err != nil {
			t.Fatal(err)
		}
	}
	before := st.Conflicts()
	// The first attempts both write before either commits.
	var wrote sync.WaitGroup
	wrote.Add(2)
	fellows := [2]*fellow{}
	errs := make(chan error, 2)
	for i, keys := range [2][2]string{{"a", "b"}, {"b", "a"}} {
		var first sync.Once
		c := &fellow{}
		c.commit = func(context.Context, *db.Queries) error {
			if c.told != 1 {
				t.Errorf("the account holds %d actions, want the last attempt's alone", c.told)
			}
			first.Do(func() { wrote.Done(); wrote.Wait() })
			return nil
		}
		fellows[i] = c
		call := WithCompanion(ctx, c)
		go func() {
			errs <- st.Tx(call, func(q *db.Queries) error {
				v, err := q.GetSetting(call, keys[0])
				if err != nil {
					return err
				}
				c.told++
				return q.SetSetting(call, db.SetSettingParams{Key: keys[1], Value: v + "+"})
			})
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	conflicts := int(st.Conflicts() - before)
	if conflicts == 0 {
		t.Fatal("no conflict was retried")
	}
	if begun := fellows[0].begun + fellows[1].begun; begun != 2+conflicts {
		t.Fatalf("the companions began %d times over %d conflicts", begun, conflicts)
	}
	for _, c := range fellows {
		if c.committed != 1 {
			t.Fatalf("a companion was told of %d commits, want one", c.committed)
		}
	}
}

// A conflict of the companion's own statements runs the action again, as one of the action's
// does.
func TestCompanionConflictRetriesTheAction(t *testing.T) {
	st := openCompanionStore(t)
	runs := 0
	c := &fellow{}
	c.commit = func(context.Context, *db.Queries) error {
		if c.begun == 1 {
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	}
	ctx := WithCompanion(context.Background(), c)
	if err := st.Tx(ctx, func(q *db.Queries) error { runs++; return set(ctx, q, "action") }); err != nil {
		t.Fatal(err)
	}
	c.want(t, 2, 1)
	if runs != 2 {
		t.Fatalf("the action ran %d times, want 2", runs)
	}
}
