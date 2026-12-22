package egresslog

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/store/db"
)

// The scopes egress_mib_per_day is counted in, as budgets.yaml says what it applies to.
const (
	scopeProxy = "egress"
	scopeFetch = "net/fetch"
)

// Limit is egress_mib_per_day of an installation with the grant g, in the bytes of a day: that of its
// tier, 0 for one that has no host to go to.
func Limit(g spec.Grant, tier spec.Tier) int64 {
	return spec.InstallBudgets(g, tier)[spec.BudgetEgress] << 20
}

// Budgets are today's budgets of the installations limits names, which it gives the bytes of a day
// for (Limit), with what each has spent of them: what a policy of the egress proxy carries. What is
// left for both ways out together is Left of the budget's own Metered.
func (s *Store) Budgets(ctx context.Context, limits map[string]int64) (map[string]egress.Budget, error) {
	today := egress.Day(s.now())
	rows, err := s.st.Q.ListAddonEgressUse(ctx, db.ListAddonEgressUseParams{
		Iids: slices.Sorted(maps.Keys(limits)), Scopes: []string{scopeProxy, scopeFetch}, Budget: spec.BudgetEgress, Day: today,
	})
	if err != nil {
		return nil, fmt.Errorf("egresslog: the egress budgets: %w", err)
	}
	out := make(map[string]egress.Budget, len(limits))
	for iid, limit := range limits {
		out[iid] = egress.Budget{Day: today, Limit: limit}
	}
	for _, r := range rows {
		b := out[r.Iid]
		if r.Scope == scopeProxy {
			b.Metered = r.Used
		} else {
			b.Fetched = r.Used
		}
		out[r.Iid] = b
	}
	return out, nil
}

// Reservation is what a request of net/fetch took of its installation's day before it went out.
type Reservation struct {
	iid   string
	day   int64
	bytes int64
}

// Reserve takes bytes, the most a request of net/fetch may cost, of what is left today of limit, the
// bytes iid has a day (Limit). false: there is less left and nothing is taken, or the installation is
// removed; the budget is whole again at the next midnight UTC. Whoever got a Reservation settles it,
// however the request ends; one a stopping panel leaves stays spent.
func (s *Store) Reserve(ctx context.Context, iid string, limit, bytes int64) (Reservation, bool, error) {
	if bytes <= 0 {
		return Reservation{}, false, fmt.Errorf("egresslog: %q reserves %d bytes", iid, bytes)
	}
	r := Reservation{iid: iid, day: egress.Day(s.now()), bytes: bytes}
	n, err := s.st.Q.ReserveAddonEgress(ctx, db.ReserveAddonEgressParams{
		Iid: iid, FetchScope: scopeFetch, MeterScope: scopeProxy, Budget: spec.BudgetEgress, Day: r.day, Amount: bytes, BudgetLimit: limit,
	})
	if err != nil {
		return Reservation{}, false, fmt.Errorf("egresslog: reserve of %q: %w", iid, err)
	}
	if n == 0 {
		return Reservation{}, false, nil
	}
	return r, true, nil
}

// Settle ends a request that reserved r: the day it was reserved in has spent what f carried in place
// of what r took, whatever the limit, as it has gone, and f stands in the journal. Both are one
// transaction. The context of the request may be over by now: give one that is not.
func (s *Store) Settle(ctx context.Context, r Reservation, f Fetch) error {
	e := f.entry(r.iid, s.now())
	err := s.st.TxRC(ctx, func(q *db.Queries) error {
		if err := addFetch(ctx, q, e); err != nil {
			return err
		}
		return q.SettleAddonEgress(ctx, db.SettleAddonEgressParams{
			Iid: r.iid, Scope: scopeFetch, Budget: spec.BudgetEgress, Day: r.day, Change: f.Up + f.Down - r.bytes,
		})
	})
	if err != nil {
		return fmt.Errorf("egresslog: settle a request of %q: %w", r.iid, err)
	}
	return nil
}
