package egresslog

import (
	"context"
	"database/sql"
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
// tier or the MiB the admin left it (addon_installs.egress_mib_per_day) when they are fewer, 0 for one
// that has no host to go to.
func Limit(g spec.Grant, tier spec.Tier, left sql.NullInt32) int64 {
	mib := spec.InstallBudgets(g, tier)[spec.BudgetEgress]
	if left.Valid {
		mib = min(mib, int64(left.Int32))
	}
	return mib << 20
}

// Budgets are today's budgets of some installations with what each has spent, as the policy of the
// egress proxy carries them. limits names the installations and what each has a day (Limit). What is
// left of a budget b for both ways out is b.Left(b.Metered, now).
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

// Claim is what a request of net/fetch asks of its installation's day before it goes out.
type Claim struct {
	IID string
	// Limit is what the installation has a day (Limit), Bytes the most the request may cost.
	Limit, Bytes int64
}

// Reservation is a Claim that was granted, until Settle.
type Reservation struct {
	iid   string
	day   int64
	bytes int64
}

// Reserve takes the bytes of c from what is left of today's budget. false: less is left and nothing is
// taken, or the installation is removed; the budget is whole again at the next midnight UTC. Whoever
// got a Reservation settles it, however the request ends; one a stopping panel leaves stays spent.
func (s *Store) Reserve(ctx context.Context, c Claim) (Reservation, bool, error) {
	if c.Bytes <= 0 {
		return Reservation{}, false, fmt.Errorf("egresslog: %q claims %d bytes", c.IID, c.Bytes)
	}
	r := Reservation{iid: c.IID, day: egress.Day(s.now()), bytes: c.Bytes}
	n, err := s.st.Q.ReserveAddonEgress(ctx, db.ReserveAddonEgressParams{
		Iid: c.IID, FetchScope: scopeFetch, MeterScope: scopeProxy, Budget: spec.BudgetEgress, Day: r.day, Amount: c.Bytes, BudgetLimit: c.Limit,
	})
	if err != nil {
		return Reservation{}, false, fmt.Errorf("egresslog: reserve for %q: %w", c.IID, err)
	}
	if n == 0 {
		s.tellExhausted(ctx, r.day, c.IID)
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
