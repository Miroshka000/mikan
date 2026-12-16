package v3store

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

var budgetWindow = time.Unix(1_800_000_000, 0)

// budgetScope is the scope whose days_per_day most tests spend.
const budgetScope = "users:grant"

func spend(t *testing.T, st *store.Store, amount, limit int64) bool {
	t.Helper()
	return spendOf(t, st, budgetScope, "days_per_day", amount, limit)
}

func spendOf(t *testing.T, st *store.Store, scope, budget string, amount, limit int64) bool {
	t.Helper()
	ctx := context.Background()
	var ok bool
	inTx(ctx, t, st, func(q *db.Queries) error {
		var err error
		ok, err = Budgets{}.Spend(ctx, q, v3auth.BudgetSpend{
			IID: "subs", Scope: scope, Budget: budget, WindowStart: budgetWindow, Amount: amount, Limit: limit,
		})
		return err
	})
	return ok
}

func usedBudget(t *testing.T, st *store.Store) int64 {
	t.Helper()
	return usedBudgetOf(t, st, budgetScope, "days_per_day")
}

func usedBudgetOf(t *testing.T, st *store.Store, scope, budget string) int64 {
	t.Helper()
	var used int64
	err := st.DB.QueryRowContext(context.Background(),
		`SELECT used FROM addon_budget_use WHERE iid = 'subs' AND scope = $1 AND budget = $2 AND window_start = $3`,
		scope, budget, budgetWindow.Unix()).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return used
}

func TestSpendStopsAtTheLimit(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	if spend(t, st, 301, 300) {
		t.Fatal("the first spending passed the limit")
	}
	if used := usedBudget(t, st); used != 0 {
		t.Fatalf("used = %d after a refused first spending", used)
	}
	if !spend(t, st, 200, 300) || !spend(t, st, 100, 300) {
		t.Fatal("a spending within the limit was refused")
	}
	if spend(t, st, 1, 300) {
		t.Fatal("a spending past the limit passed")
	}
	if used := usedBudget(t, st); used != 300 {
		t.Fatalf("used = %d, want 300", used)
	}
}

// A scope spends its own counter: another scope's budget of the same name, spent to its
// limit, takes nothing from it (budgets.yaml: each scope counts on its own).
func TestSpendIsTheScopes(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	const budget = "changes_per_day"
	if !spendOf(t, st, "users:write", budget, 1, 1) || spendOf(t, st, "users:write", budget, 1, 1) {
		t.Fatal("users:write: want one spending within its limit of 1")
	}
	if !spendOf(t, st, "org:write", budget, 3, 3) {
		t.Fatal("users:write's spent budget took from org:write's")
	}
	if a, b := usedBudgetOf(t, st, "users:write", budget), usedBudgetOf(t, st, "org:write", budget); a != 1 || b != 3 {
		t.Fatalf("used = %d and %d, want 1 and 3", a, b)
	}
}

// A refused call gives back what it spent, and never more than the window holds.
func TestRefundGivesTheSpendingBack(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	if !spend(t, st, 1, 1) || spend(t, st, 1, 1) {
		t.Fatal("want one spending within the limit of 1")
	}
	refund := func(amount int64) {
		ctx := context.Background()
		inTx(ctx, t, st, func(q *db.Queries) error {
			return Budgets{}.Refund(ctx, q, v3auth.BudgetSpend{IID: "subs", Scope: budgetScope, Budget: "days_per_day", WindowStart: budgetWindow, Amount: amount})
		})
	}
	refund(1)
	if used := usedBudget(t, st); used != 0 {
		t.Fatalf("used = %d after the refund, want 0", used)
	}
	refund(1)
	if used := usedBudget(t, st); used != 0 {
		t.Fatalf("used = %d after a refund of nothing, want 0", used)
	}
	if !spend(t, st, 1, 1) {
		t.Fatal("the refunded unit is not spendable again")
	}
}

// A spending is undone with the action that rolls back.
func TestSpendRollsBackWithTheAction(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	ctx := context.Background()
	err := st.Tx(ctx, func(q *db.Queries) error {
		ok, err := Budgets{}.Spend(ctx, q, v3auth.BudgetSpend{IID: "subs", Scope: budgetScope, Budget: "days_per_day", WindowStart: budgetWindow, Amount: 5, Limit: 10})
		if err != nil || !ok {
			t.Fatalf("spend = %v, %v", ok, err)
		}
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if used := usedBudget(t, st); used != 0 {
		t.Fatalf("used = %d after a rollback", used)
	}
}

func TestSpendNegativeAmountIsRefused(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	err := st.Tx(context.Background(), func(q *db.Queries) error {
		_, err := Budgets{}.Spend(context.Background(), q, v3auth.BudgetSpend{IID: "subs", Scope: budgetScope, Budget: "days_per_day", WindowStart: budgetWindow, Amount: -5, Limit: 10})
		return err
	})
	if err == nil {
		t.Fatal("a negative amount gave the budget back")
	}
}

// Spendings at once never pass the limit together.
func TestConcurrentSpendsKeepTheLimit(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	const spenders, limit = 12, 5
	var passed atomic.Int64
	var wg sync.WaitGroup
	for range spenders {
		wg.Go(func() {
			var ok bool
			err := st.Tx(context.Background(), func(q *db.Queries) error {
				var err error
				ok, err = Budgets{}.Spend(context.Background(), q, v3auth.BudgetSpend{IID: "subs", Scope: budgetScope, Budget: "days_per_day", WindowStart: budgetWindow, Amount: 1, Limit: limit})
				return err
			})
			if err != nil {
				t.Error(err)
			}
			if ok {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if used := usedBudget(t, st); used != limit || passed.Load() != limit {
		t.Fatalf("used = %d, %d spendings passed; want %d", used, passed.Load(), limit)
	}
}
