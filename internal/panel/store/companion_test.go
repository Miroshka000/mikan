package store_test

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/action"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

func TestCompanion(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, tt := range []struct {
		name string
		test func(t *testing.T, st *store.Store)
	}{
		{"commits with the action", companionCommitsWithTheAction},
		{"waits for the action to succeed", companionWaitsForTheActionToSucceed},
		{"leaves after the first commit", companionLeavesAfterTheFirstCommit},
		{"is left to the action", companionIsLeftToTheAction},
		{"stays with the outer transaction", companionStaysWithTheOuterTransaction},
		{"is not told of a failed commit", companionIsNotToldOfAFailedCommit},
		{"starts over on a conflict", companionStartsOverOnAConflict},
		{"has the action run again on its own conflict", companionConflictRunsTheActionAgain},
	} {
		if _, err := st.DB.ExecContext(ctx, "DELETE FROM settings"); err != nil {
			t.Fatal(err)
		}
		t.Run(tt.name, func(t *testing.T) { tt.test(t, st) })
	}
}

// told fails unless c began and was told of a commit so many times.
func told(t *testing.T, c *storetest.Companion, begins, commits int) {
	t.Helper()
	if c.Begins != begins || c.Commits != commits {
		t.Fatalf("the companion began %d times and was told of %d commits, want %d and %d", c.Begins, c.Commits, begins, commits)
	}
}

func put(ctx context.Context, q *db.Queries, key, value string) error {
	return q.SetSetting(ctx, db.SetSettingParams{Key: key, Value: value})
}

// kept is what is kept under key, "" when nothing is.
func kept(ctx context.Context, t *testing.T, st *store.Store, key string) string {
	t.Helper()
	v, err := st.Q.GetSetting(ctx, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return v
}

// The companion writes in the transaction of the action, Tx and TxRC alike: both are kept, and
// when the companion refuses, neither is and the call gets its error as it is.
func companionCommitsWithTheAction(t *testing.T, st *store.Store) {
	refused := errors.New("refused")
	for name, tx := range map[string]func(context.Context, func(*db.Queries) error) error{"Tx": st.Tx, "TxRC": st.TxRC} {
		t.Run(name, func(t *testing.T) {
			var answer error
			c := &storetest.Companion{OnCommit: func(ctx context.Context, q *db.Queries) error {
				return errors.Join(put(ctx, q, "companion "+name, "v"), answer)
			}}
			ctx := store.WithCompanion(context.Background(), c)

			answer = refused
			if err := tx(ctx, func(q *db.Queries) error { return put(ctx, q, "action "+name, "v") }); !errors.Is(err, refused) {
				t.Fatalf("the refusal came back as %v", err)
			}
			told(t, c, 1, 0)
			if kept(ctx, t, st, "action "+name) != "" || kept(ctx, t, st, "companion "+name) != "" {
				t.Fatal("a refused action left something behind")
			}

			answer = nil
			if err := tx(ctx, func(q *db.Queries) error { return put(ctx, q, "action "+name, "v") }); err != nil {
				t.Fatal(err)
			}
			told(t, c, 2, 1)
			if kept(ctx, t, st, "action "+name) == "" || kept(ctx, t, st, "companion "+name) == "" {
				t.Fatal("the action or its companion is not kept")
			}
		})
	}
}

// An action that fails never gets to the companion's Commit, and its next try in the same call
// (after the slots are topped up, on a row changed meanwhile) takes the companion along.
func companionWaitsForTheActionToSucceed(t *testing.T, st *store.Store) {
	failed := errors.New("failed")
	commits := 0
	c := &storetest.Companion{OnCommit: func(context.Context, *db.Queries) error { commits++; return nil }}
	ctx := store.WithCompanion(context.Background(), c)
	if err := st.Tx(ctx, func(*db.Queries) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	told(t, c, 1, 0)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_ = st.Tx(ctx, func(*db.Queries) error { panic("boom") })
	}()
	told(t, c, 2, 0)
	if commits != 0 {
		t.Fatal("Commit was called for an action that failed")
	}
	if err := st.Tx(ctx, func(q *db.Queries) error { return put(ctx, q, "action", "v") }); err != nil {
		t.Fatal(err)
	}
	told(t, c, 3, 1)
	if commits != 1 {
		t.Fatalf("Commit was called %d times, want once", commits)
	}
}

// Only the first transaction of a call to commit is its action: what the call writes after it
// (a refund, a message told as sent) goes without the companion.
func companionLeavesAfterTheFirstCommit(t *testing.T, st *store.Store) {
	c := &storetest.Companion{}
	ctx := store.WithCompanion(context.Background(), c)
	if err := st.Tx(ctx, func(q *db.Queries) error { return put(ctx, q, "action", "v") }); err != nil {
		t.Fatal(err)
	}
	c.OnCommit = func(context.Context, *db.Queries) error { return errors.New("called again") }
	if err := st.TxRC(ctx, func(q *db.Queries) error { return put(ctx, q, "after", "v") }); err != nil {
		t.Fatal(err)
	}
	told(t, c, 1, 1)
}

// A transaction that is not the action goes on WithoutCompanion, and leaves the companion to
// the action after it.
func companionIsLeftToTheAction(t *testing.T, st *store.Store) {
	c := &storetest.Companion{}
	ctx := store.WithCompanion(context.Background(), c)
	if err := st.TxRC(store.WithoutCompanion(ctx), func(q *db.Queries) error { return put(ctx, q, "slots", "v") }); err != nil {
		t.Fatal(err)
	}
	told(t, c, 0, 0)
	if err := st.Tx(ctx, func(q *db.Queries) error { return put(ctx, q, "action", "v") }); err != nil {
		t.Fatal(err)
	}
	told(t, c, 1, 1)
}

// One transaction at a time has the companion: one opened inside another's callback commits
// first and must not pass for the action.
func companionStaysWithTheOuterTransaction(t *testing.T, st *store.Store) {
	c := &storetest.Companion{OnCommit: func(ctx context.Context, _ *db.Queries) error {
		if kept(ctx, t, st, "inner") == "" {
			t.Error("the companion went with the inner transaction")
		}
		return nil
	}}
	ctx := store.WithCompanion(context.Background(), c)
	err := st.TxRC(ctx, func(q *db.Queries) error {
		if err := st.TxRC(ctx, func(in *db.Queries) error { return put(ctx, in, "inner", "v") }); err != nil {
			return err
		}
		told(t, c, 1, 0)
		return put(ctx, q, "outer", "v")
	})
	if err != nil {
		t.Fatal(err)
	}
	told(t, c, 1, 1)
}

// A transaction that fails at COMMIT itself was no action: the companion is not told of one.
func companionIsNotToldOfAFailedCommit(t *testing.T, st *store.Store) {
	call, leave := context.WithCancel(context.Background())
	defer leave()
	// The client leaves between the companion's writing and COMMIT.
	c := &storetest.Companion{OnCommit: func(ctx context.Context, q *db.Queries) error {
		defer leave()
		return put(ctx, q, "companion", "v")
	}}
	ctx := store.WithCompanion(call, c)
	// database/sql may have rolled back by itself before COMMIT finds ctx over.
	err := st.Tx(ctx, func(q *db.Queries) error { return put(ctx, q, "action", "v") })
	if !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("got %v", err)
	}
	told(t, c, 1, 0)
	if kept(context.Background(), t, st, "action") != "" || kept(context.Background(), t, st, "companion") != "" {
		t.Fatal("a transaction that did not commit left something behind")
	}
}

// Two calls that each read what the other writes: PostgreSQL lets one commit and fails the
// other at its COMMIT, after its companion wrote. The action runs again, and what it spends is
// counted once.
func companionStartsOverOnAConflict(t *testing.T, st *store.Store) {
	for _, k := range []string{"a", "b"} {
		if err := put(context.Background(), st.Q, k, "0"); err != nil {
			t.Fatal(err)
		}
	}
	before := st.Conflicts()
	// The first attempts both write before either commits.
	var wrote sync.WaitGroup
	wrote.Add(2)
	var companions [2]*storetest.Companion
	errs := make(chan error, 2)
	for i, keys := range [2][2]string{{"a", "b"}, {"b", "a"}} {
		ledger := new(action.Ledger)
		var first sync.Once
		companions[i] = &storetest.Companion{OnBegin: ledger.Reset, OnCommit: func(ctx context.Context, q *db.Queries) error {
			spent := strconv.FormatInt(ledger.Spent()[action.Days], 10)
			err := put(ctx, q, "spent "+keys[0], spent)
			first.Do(func() { wrote.Done(); wrote.Wait() })
			return err
		}}
		call := action.With(context.Background(), action.Call{Actor: action.Addon, Ledger: ledger})
		call = store.WithCompanion(call, companions[i])
		go func() {
			errs <- st.Tx(call, func(q *db.Queries) error {
				v, err := q.GetSetting(call, keys[0])
				if err != nil {
					return err
				}
				action.Spend(call, action.Days, 10)
				return put(call, q, keys[1], v+"+")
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
	if begins := companions[0].Begins + companions[1].Begins; begins != 2+conflicts {
		t.Fatalf("the companions began %d times over %d conflicts", begins, conflicts)
	}
	for i, key := range []string{"a", "b"} {
		if spent := kept(context.Background(), t, st, "spent "+key); companions[i].Commits != 1 || spent != "10" {
			t.Errorf("a call told of %d commits spent %s days, want one and 10", companions[i].Commits, spent)
		}
	}
}

// A conflict of the companion's own statements runs the action again, as one of the action's
// does.
func companionConflictRunsTheActionAgain(t *testing.T, st *store.Store) {
	runs := 0
	c := &storetest.Companion{}
	c.OnCommit = func(context.Context, *db.Queries) error {
		if c.Begins == 1 {
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	}
	ctx := store.WithCompanion(context.Background(), c)
	if err := st.Tx(ctx, func(q *db.Queries) error { runs++; return put(ctx, q, "action", "v") }); err != nil {
		t.Fatal(err)
	}
	told(t, c, 2, 1)
	if runs != 2 {
		t.Fatalf("the action ran %d times, want 2", runs)
	}
}
