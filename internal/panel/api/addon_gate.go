package api

import (
	"context"
	"sync"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// AddonGate is what the API needs to serve the addon listener (spec §5, §6): the tokens, the
// installation's rate, the objects, idempotency keys and budgets. nil in Deps: no addon gets
// in, every request on that listener answers 401 unauthorized.
type AddonGate struct {
	Tokens      v3auth.TokenService
	Limits      v3auth.RateLimiter
	Objects     v3auth.ObjectResolver
	Idempotency v3auth.IdempotencyStore
	Budgets     v3auth.BudgetStore
	// Exhausted is told of a call answered 429 budget_exhausted, of each one: it tells the admin once
	// a window (§4.6). nil: nobody is told.
	Exhausted func(ctx context.Context, s v3auth.BudgetSpend)
	// Tx is the panel's store.Tx: the short transactions of the idempotency key and the
	// budget before the action and of the kept answer after it.
	Tx func(ctx context.Context, fn func(q *db.Queries) error) error
	// UIBundles keeps the bundles of the addons' pages (§8.6); nil: the panel runs without a
	// data directory and takes none.
	UIBundles UIBundleStore

	// uploads are the bundles read now (put-addon-ui-bundle).
	uploads uploadSlots

	// inFlight are the (installation, key) pairs whose action runs now: a second request with
	// the same key answers idempotency_in_progress rather than running the action twice. The
	// panel is one process, as the rate counters of §4.6 are.
	inFlightMu sync.Mutex
	inFlight   map[string]bool
}

// claim takes the key of iid for the request; false: a request with it runs now.
func (g *AddonGate) claim(iid, key string) bool {
	g.inFlightMu.Lock()
	defer g.inFlightMu.Unlock()
	id := iid + "\x00" + key
	if g.inFlight[id] {
		return false
	}
	if g.inFlight == nil {
		g.inFlight = map[string]bool{}
	}
	g.inFlight[id] = true
	return true
}

func (g *AddonGate) release(iid, key string) {
	g.inFlightMu.Lock()
	defer g.inFlightMu.Unlock()
	delete(g.inFlight, iid+"\x00"+key)
}
