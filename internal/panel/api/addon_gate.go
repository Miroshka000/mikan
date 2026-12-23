package api

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// AddonGate is what the API needs to serve the addon listener (spec §5, §6): the tokens, the
// installation's rate, the objects, idempotency keys and budgets. nil in Deps: no addon gets
// in, every request on that listener answers 401 unauthorized.
type AddonGate struct {
	// Peers says who calls from an address before anything reads the database (§10.1); without it
	// nobody is known, and no addon gets in.
	Peers  AddonPeers
	Tokens v3auth.TokenService
	Limits v3auth.RateLimiter
	// Holding is the installation that holds the bot, "" for none: its calls of the Bot API have the
	// holder's rate, and those of others the usual one. nil: nobody holds it.
	Holding func(ctx context.Context) (iid string, err error)
	// Given are the calls the updates and the notices give the bot's holder; nil: none do.
	Given       GivenCalls
	Objects     v3auth.ObjectResolver
	Idempotency v3auth.IdempotencyStore
	Budgets     v3auth.BudgetStore
	// Access keeps the objects the addons' actions made (own, §4.7), Journal the lines of those
	// actions (§6.9): both in the action's own transaction (addonAction).
	Access  v3auth.ObjectAccessStore
	Journal ActionJournal
	// Handles make what stands for an account and a device in the answers (§4.7, §9.4).
	Handles *v3store.Handles
	// Activity counts what the addons read of personal data and what is refused to them (§6.9); nil:
	// nobody counts.
	Activity *activity.Recorder
	// Exhausted is told of a call answered 429 budget_exhausted, of each one: it tells the admin once
	// a window (§4.6). nil: nobody is told.
	Exhausted func(ctx context.Context, s v3auth.BudgetSpend)
	// Tx is the panel's store.Tx: the short transactions of the budget before the action and of
	// the kept answer after it.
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
	// NetFetch makes the requests of the addons (§9.3), Secrets are the secrets they use.
	NetFetch *netfetch.Runner
	Secrets  *v3secrets.Uses
	// reads are the secrets the addons have read, for the journal (get-addon-secret).
	reads secretReads

	// links are the subscriptions whose link the panel sent last (send-subscription-link).
	links linkSends

	// rechecks are the accounts Telegram was asked about last (get-account-membership).
	rechecks account.Rechecks

	// uploads are the bundles read now (put-addon-ui-bundle).
	uploads uploadSlots

	// docs are the descriptions of the API made for the installations' grants (get-addon-openapi).
	docs addonDocs
	// held is what Holding said last.
	held heldBot
	// calls are the requests at work now (addonCallsAtOnce).
	calls callSlots
	// invoices are those of addonInvoiceOp, which are not among calls.
	invoices callSlots
	// bodies are the turns of the large bodies huma decodes (addonBody).
	bodies bodySlots

	// inFlight are the (installation, key) pairs whose action runs now: a second request with
	// the same key answers idempotency_in_progress rather than running the action twice. The
	// panel is one process, as the rate counters of §4.6 are.
	inFlightMu sync.Mutex
	inFlight   map[string]bool

	// kept is how much the answers kept for the keys take.
	kept keptAnswers
	// eventRefusals are the refusals of the actions by events the journal was told of.
	eventRefusals toldRefusals
}

// GivenCalls are the calls an update or a notice gives the bot's holder (§8.2): holder.Credits.
type GivenCalls interface {
	// TakeByInteraction takes one of those of the interaction itx, which iid was given; "" for iid: it is
	// not known yet who calls. to is whose interaction it is, "" when there is no call left.
	TakeByInteraction(iid, itx string) (to string)
}

// ActionJournal writes the line of an addon's action (audit.Journal): Open in its transaction, Fill
// with what the handler says of it after.
type ActionJournal interface {
	Open(ctx context.Context, q *db.Queries, now time.Time, e audit.Entry) (int64, error)
	Fill(ctx context.Context, q *db.Queries, id int64, e audit.Entry) error
}

// AddonPeers is the addresses of the addons as the host told them, in the panel's memory
// (v3store.HostTable).
type AddonPeers interface {
	// ByAddr is the installation at an address of the addons' bridge.
	ByAddr(addr netip.Addr) (v3store.HostPeer, bool)
	// Externals is how many installations share 127.0.0.1, the admin's own processes (§11.3).
	Externals() int
}

// localAddons is the one address off the bridge an addon calls from.
var localAddons = netip.AddrFrom4([4]byte{127, 0, 0, 1})

// peer is who calls from addr: the installation of an address of the bridge, or, with no IID, one of
// the admin's own processes, whose credential alone tells which. false: nobody the host knows.
func (g *AddonGate) peer(addr netip.Addr) (v3store.HostPeer, bool) {
	switch {
	case g == nil || g.Peers == nil:
		return v3store.HostPeer{}, false
	case addr == localAddons:
		return v3store.HostPeer{}, true
	}
	return g.Peers.ByAddr(addr)
}

// count counts a call of from before anything reads the database (§4.6): among the installation's own,
// or among all from 127.0.0.1, whose own count follows once the token has told whose it is. holder: it
// is one of the bot's holder that counts in no rate of its own (v3auth.RateLimiter.AllowHolder).
func (g *AddonGate) count(from v3store.HostPeer, mutating, holder bool, now time.Time) (string, time.Duration) {
	switch {
	case from.IID == "":
		return g.Limits.AllowLocal(g.Peers.Externals(), holder, now)
	case holder:
		return g.Limits.AllowHolder(from.IID, from.Epoch, now)
	}
	return g.Limits.Allow(from.IID, from.Epoch, mutating, now)
}

// heldFor is how long an answer of Holding is good for: a call asks it before the rate is counted, so a
// flood of them must cost no reads of its own. The holder after this one has the usual rate till then.
const heldFor = 200 * time.Millisecond

// heldRead bounds a read of Holding.
const heldRead = 2 * time.Second

// heldBot remembers who holds the bot.
type heldBot struct {
	mu   sync.Mutex
	iid  string
	read time.Time
}

// holds: iid has the bot.
func (g *AddonGate) holds(ctx context.Context, iid string) bool {
	if g.Holding == nil || iid == "" {
		return false
	}
	g.held.mu.Lock()
	defer g.held.mu.Unlock()
	if time.Since(g.held.read) >= heldFor {
		// One that is not read leaves the last: the call itself fails where the database does. A caller
		// that breaks off does not end a read the next ones go by.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), heldRead)
		defer cancel()
		if now, err := g.Holding(ctx); err == nil {
			g.held.iid = now
		}
		g.held.read = time.Now()
	}
	return g.held.iid == iid
}

// given takes the call of from that came with the interaction itx from those an update or a notice gave,
// and tells whose they are; "": it is counted as any other.
func (g *AddonGate) given(from v3store.HostPeer, itx string) string {
	if itx == "" || g.Given == nil {
		return ""
	}
	return g.Given.TakeByInteraction(from.IID, itx)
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
