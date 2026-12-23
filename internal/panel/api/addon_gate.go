package api

import (
	"context"
	"sync"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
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
	// Tx is the panel's store.Tx: the short transactions of the idempotency key and the
	// budget before the action and of the kept answer after it.
	Tx func(ctx context.Context, fn func(q *db.Queries) error) error
	// UIBundles keeps the bundles of the addons' pages (§8.6); nil: the panel runs without a
	// data directory and takes none.
	UIBundles UIBundleStore
	// Inbox is where what the panel asks of the addons waits for their polls (§12.3), a call of an
	// addon's page among it; nil: no addon takes any work.
	Inbox *inbox.Dispatcher
	// Runtimes keeps what the panel knows of the addons' processes (§12.2, §12.4): their last
	// handshake, the code of the last one refused and what they report of themselves.
	Runtimes *v3store.Runtimes

	// uploads are the bundles read now (put-addon-ui-bundle).
	uploads uploadSlots

	// docs are the descriptions of the API made for the installations' grants (get-addon-openapi).
	docs addonDocs
	// calls are the requests at work now (addonCallsAtOnce).
	calls callSlots

	// inFlight are the (installation, key) pairs whose action runs now: a second request with
	// the same key answers idempotency_in_progress rather than running the action twice. The
	// panel is one process, as the rate counters of §4.6 are.
	inFlightMu sync.Mutex
	inFlight   map[string]bool
}

// readTime is when the credential of a request is read, by the clock of the inbox, which tells by it
// how old the read is (inbox.PollRequest.ReadAt); zero without one.
func (g *AddonGate) readTime() time.Time {
	if g.Inbox == nil {
		return time.Time{}
	}
	return g.Inbox.Now()
}

// stale: c was read too long ago to act by it.
func (g *AddonGate) stale(c addonCaller) bool {
	return c.readAt.IsZero() || g.readTime().Sub(c.readAt) >= inbox.FreshFor
}

// reread is the installation c's credential is of as it reads now, and c as read now.
func (g *AddonGate) reread(ctx context.Context, c addonCaller) (addonCaller, v3auth.Principal, error) {
	c.readAt = g.readTime()
	p, err := g.Tokens.Authenticate(ctx, c.credential.Token, c.credential.Peer)
	return c, p, err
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
