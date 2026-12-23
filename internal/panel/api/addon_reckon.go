package api

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// errNotReckoned is an action of a body budget that told nothing of what it spends: it must not
// become a gift nobody counts.
var errNotReckoned = errors.New("the action does not tell what it spends of its budget")

// reckonedOps are the operations of a body budget (Mark.Budget: days, bytes, money) whose
// handlers tell what they spend. The rest are closed to addons.
var reckonedOps = map[string]bool{}

// addonReckons opens the operations ops of a body budget to addons: what the domain does for them
// tells, in the transaction of the action, how much it spends (action.Spend) or that it is within
// the bounds and spends nothing (action.Checked). The file with the handlers says so in its init.
func addonReckons(ops ...string) {
	for _, id := range ops {
		if mark, ok := addonauth.MarkOf(id); !ok || len(mark.Budget) == 0 {
			panic(fmt.Sprintf("api: %s spends no budget of its body in spec/addons", id))
		}
		reckonedOps[id] = true
	}
}

// callUnits are the units of the budgets a call spends one of (operations/users.yaml: the
// counters are spent a call and are not in budget). Days, bytes, tariff switches, money,
// recipients and MiB go by what the action gives, as it tells itself (reckon): one unit a call
// would let a call give a month or a whole volume for one day or one byte.
var callUnits = []string{"actions", "changes", "subscriptions", "node_checks", "promocodes",
	"transfer_requests", "identity_links", "messages", "alerts", "events", "intents", "job_runs"}

// addonSpends are the windowed counters of scope that bind p's tier, one unit a call. The
// limit is the grant's for scope, and so is the counter: a budget it leaves at zero is
// closed, as Decide reads it.
func addonSpends(p v3auth.Principal, scope string, now time.Time) []v3auth.BudgetSpend {
	var out []v3auth.BudgetSpend
	for _, limit := range spec.Scopes[scope].Limits {
		if b := spec.Budgets[limit.Name]; countedInWindow(b) && bindsTier(limit, p.Tier) && slices.Contains(callUnits, b.Unit) {
			out = append(out, spendOf(p, scope, limit.Name, 1, now))
		}
	}
	return out
}

// countedInWindow: b is spent within a window and counted in addon_budget_use, no bound, list or
// quota and no rate.
func countedInWindow(b spec.Budget) bool {
	_, counted := v3auth.BudgetWindows[b.Window]
	return counted && b.Kind == ""
}

func bindsTier(limit spec.ScopeLimit, tier addonauth.Tier) bool {
	return len(limit.Tiers) == 0 || slices.Contains(limit.Tiers, spec.Tier(tier))
}

// spendOf is amount of a windowed budget of scope in its window at now.
func spendOf(p v3auth.Principal, scope, budget string, amount int64, now time.Time) v3auth.BudgetSpend {
	window := v3auth.BudgetWindows[spec.Budgets[budget].Window]
	return v3auth.BudgetSpend{IID: p.IID, Scope: scope, Budget: budget, WindowStart: now.UTC().Truncate(window),
		Amount: amount, Limit: p.Grant[scope].Limits[budget]}
}

// reckon is what the action spends of the budgets of its scope by what it told in its
// transaction, over the units the call spent before it: of 50 subscriptions made at once the
// call has spent one. An amount past the whole limit of a window is refused for good (past). An
// operation the contract gives no body budget spends nothing here, whatever the domain tells of it.
func reckon(p v3auth.Principal, mark addonauth.Mark, ledger *action.Ledger, prepaid []v3auth.BudgetSpend, now time.Time) ([]v3auth.BudgetSpend, error) {
	if len(mark.Budget) == 0 {
		return nil, nil
	}
	if !ledger.Reckoned() {
		return nil, errNotReckoned
	}
	told := ledger.Spent()
	counted := map[action.Budget]bool{}
	var out []v3auth.BudgetSpend
	for _, limit := range spec.Scopes[mark.Scope].Limits {
		b := spec.Budgets[limit.Name]
		unit := action.Budget(b.Unit)
		if !countedInWindow(b) {
			continue
		}
		counted[unit] = true
		s := spendOf(p, mark.Scope, limit.Name, told[unit], now)
		if s.Amount == 0 || !bindsTier(limit, p.Tier) {
			continue
		}
		if s.Amount > s.Limit {
			return nil, &budgetExhausted{spend: s, past: true}
		}
		if s.Amount -= prepaidOf(prepaid, limit.Name); s.Amount > 0 {
			out = append(out, s)
		}
	}
	for unit, amount := range told {
		if amount > 0 && !counted[unit] {
			return nil, fmt.Errorf("the action spends %s, of which %s has no budget", unit, mark.Scope)
		}
	}
	return out, nil
}

func prepaidOf(prepaid []v3auth.BudgetSpend, budget string) int64 {
	for _, s := range prepaid {
		if s.Budget == budget {
			return s.Amount
		}
	}
	return 0
}
