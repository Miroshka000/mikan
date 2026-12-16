package v3store

import (
	"context"
	"fmt"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Budgets is v3auth.BudgetStore over addon_budget_use.
type Budgets struct{}

var _ v3auth.BudgetStore = Budgets{}

// Spend adds the amount in one conditional upsert: of two spendings at once the second
// waits for the first's row and checks the limit against its sum.
func (Budgets) Spend(ctx context.Context, q *db.Queries, s v3auth.BudgetSpend) (bool, error) {
	if s.Amount < 0 {
		return false, fmt.Errorf("v3store: budget %s of %s of %q: negative amount %d", s.Budget, s.Scope, s.IID, s.Amount)
	}
	n, err := q.SpendAddonBudget(ctx, db.SpendAddonBudgetParams{
		Iid: s.IID, Scope: s.Scope, Budget: s.Budget, WindowStart: s.WindowStart.Unix(), Amount: s.Amount, BudgetLimit: s.Limit,
	})
	if err != nil {
		return false, fmt.Errorf("v3store: spend budget %s of %s of %q: %w", s.Budget, s.Scope, s.IID, err)
	}
	return n == 1, nil
}

// Refund implements v3auth.BudgetStore.
func (Budgets) Refund(ctx context.Context, q *db.Queries, s v3auth.BudgetSpend) error {
	err := q.RefundAddonBudget(ctx, db.RefundAddonBudgetParams{
		Iid: s.IID, Scope: s.Scope, Budget: s.Budget, WindowStart: s.WindowStart.Unix(), Amount: s.Amount,
	})
	if err != nil {
		return fmt.Errorf("v3store: refund budget %s of %s of %q: %w", s.Budget, s.Scope, s.IID, err)
	}
	return nil
}
