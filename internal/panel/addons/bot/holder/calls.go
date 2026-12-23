package holder

import (
	"context"
	"errors"
	"sync"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// ErrConflict ends a getUpdates that another one of the same installation came after, as Telegram
// has it: 409.
var ErrConflict = errors.New("holder: another getUpdates came")

// ErrStopping ends the getUpdates that wait as the panel stops (Close).
var ErrStopping = errors.New("holder: the panel is stopping")

// call is a call of an installation in progress; stop ends its context with a cause.
type call struct {
	stop context.CancelCauseFunc
	poll bool
}

// calls are the calls in progress, by installation.
type calls struct {
	mu     sync.Mutex
	of     map[string]map[*call]struct{}
	closed bool
}

// Track is ctx for a call of the installation iid: Revoke ends it with the refusal as its
// context.Cause. The caller looks at the grant once more after Track, or a suspension just before
// it goes unnoticed, and calls done when the call is over.
func (h *Holder) Track(ctx context.Context, iid string) (tracked context.Context, done func()) {
	return h.calls.enter(ctx, iid, false)
}

// Revoke implements v3auth.BotRevoker: the calls of iid that wait end within the moment.
func (h *Holder) Revoke(iid string) { h.calls.end(iid, refuse(addonauth.CodeGrantSuspended)) }

// Close ends the getUpdates that wait, now and from now on: one waits longer than a stop of the panel
// gives the requests in flight.
func (h *Holder) Close() {
	h.calls.mu.Lock()
	defer h.calls.mu.Unlock()
	h.calls.closed = true
	for iid := range h.calls.of {
		h.calls.stop(iid, ErrStopping, true)
	}
}

// enter counts a call of iid; a poll takes the place of the one before it.
func (c *calls) enter(ctx context.Context, iid string, poll bool) (context.Context, func()) {
	ctx, stop := context.WithCancelCause(ctx)
	k := &call{stop: stop, poll: poll}
	c.mu.Lock()
	defer c.mu.Unlock()
	if poll {
		c.stop(iid, ErrConflict, true)
		if c.closed {
			stop(ErrStopping)
		}
	}
	if c.of[iid] == nil {
		c.of[iid] = map[*call]struct{}{}
	}
	c.of[iid][k] = struct{}{}
	return ctx, func() {
		stop(nil)
		c.mu.Lock()
		defer c.mu.Unlock()
		if delete(c.of[iid], k); len(c.of[iid]) == 0 {
			delete(c.of, iid)
		}
	}
}

// end ends all the calls of iid with cause.
func (c *calls) end(iid string, cause error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stop(iid, cause, false)
}

// stop ends the calls of iid, or its polls alone, with cause. Under c.mu.
func (c *calls) stop(iid string, cause error, polls bool) {
	for k := range c.of[iid] {
		if k.poll || !polls {
			k.stop(cause)
		}
	}
}

// refuse is the refusal of code; the handler switches its hint to the reader's language.
func refuse(code addonauth.Code) *v3auth.Problem { return v3auth.NewProblem(code, spec.LangEn) }
