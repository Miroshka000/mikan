package account

import (
	"context"
	"maps"
	"sync"
	"time"
)

// recheckEvery is how often Telegram is asked of one account.
const recheckEvery = 3 * time.Second

// Rechecks are the accounts Telegram was asked about within recheckEvery, with its answers, a silence
// among them: a tap on «I have joined» repeated at once gets the answer of the first. The zero value is
// ready.
type Rechecks struct {
	mu   sync.Mutex
	last map[int64]*recheck
}

type recheck struct {
	at     time.Time
	done   chan struct{} // closed when member is told
	member *bool
}

// ask is what ask says of tgID, or what it said within recheckEvery before now; one that runs is
// waited for, as long as ctx lets. ask outlives the call that started it: others wait for it.
func (r *Rechecks) ask(ctx context.Context, tgID int64, now time.Time, ask func(ctx context.Context) *bool) *bool {
	c, mine := r.take(tgID, now)
	if mine {
		defer close(c.done)
		c.member = ask(context.WithoutCancel(ctx))
		return c.member
	}
	select {
	case <-c.done:
		return c.member
	case <-ctx.Done():
		return nil
	}
}

// take is the check of tgID that counts at now; mine: the caller makes it.
func (r *Rechecks) take(tgID int64, now time.Time) (c *recheck, mine bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.DeleteFunc(r.last, func(_ int64, c *recheck) bool { return now.Sub(c.at) >= recheckEvery })
	if c, asked := r.last[tgID]; asked {
		return c, false
	}
	if r.last == nil {
		r.last = map[int64]*recheck{}
	}
	c = &recheck{at: now, done: make(chan struct{})}
	r.last[tgID] = c
	return c, true
}
