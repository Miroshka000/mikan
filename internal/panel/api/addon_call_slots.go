package api

import (
	"context"
	"sync"
	"time"
)

const (
	// addonCallsAtOnce bounds the requests of one installation the panel works on at once: the
	// rate counts them by the second, not how long each takes. It is under half of the
	// connections the addons share (store.ForAddon), so one installation with slow reads leaves
	// the others theirs.
	addonCallsAtOnce = 3
	// addonCallWait is how long a request past addonCallsAtOnce waits for one before it to end: a
	// burst of quick calls goes through one after another. addonCallRetry is when to come back
	// after a refusal.
	addonCallWait  = 2 * time.Second
	addonCallRetry = time.Second
	// addonCallsLimit names the limit in a refusal (rate_limited's value): it is the panel's own,
	// no budget of budgets.yaml.
	addonCallsLimit = "calls_at_once"
)

// An invoice waits for the payment adapter, which may hang: it is one of addonCallsAtOnce of its own, so
// that the rest of the addon goes on without the ways to pay.
const (
	addonInvoiceOp     = "create-account-invoice"
	addonInvoicesLimit = "invoices_at_once"
)

// addonWaitingOps are the operations that wait for something other than the database, each with a
// limit of its own (rate_limited in errors.yaml): a poll for its first item (pending_polls), a
// request out for its answer (net_fetch), the bundle of the pages for its bytes (ui_bundle_uploads).
var addonWaitingOps = map[string]bool{"poll-addon-inbox": true, "fetch-addon-net": true, uiBundleOp: true}

// callSlots are the requests of addons at work now, by installation. The panel is one process, as
// the rate counters of §4.6 are.
type callSlots struct {
	mu   sync.Mutex
	busy map[string]chan struct{}
}

// take holds a slot of iid's until release, waiting up to addonCallWait for one; release is nil
// when none came free.
func (c *callSlots) take(ctx context.Context, iid string) (release func()) {
	slots := c.of(iid)
	select {
	case slots <- struct{}{}:
		return func() { <-slots }
	default:
	}
	timeout := time.NewTimer(addonCallWait)
	defer timeout.Stop()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }
	case <-timeout.C:
	case <-ctx.Done():
	}
	return nil
}

func (c *callSlots) of(iid string) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy == nil {
		c.busy = map[string]chan struct{}{}
	}
	if c.busy[iid] == nil {
		c.busy[iid] = make(chan struct{}, addonCallsAtOnce)
	}
	return c.busy[iid]
}
