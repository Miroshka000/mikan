package account

import (
	"context"
	"maps"
	"sync"
	"time"
)

// recheckEvery is how often Telegram is asked of one account.
const recheckEvery = 3 * time.Second

// membership is what Telegram is asked: whether the account is in the chat.
type membership struct {
	chat string
	tgID int64
}

// Rechecks are the accounts Telegram was asked about within recheckEvery, with its answers, a silence
// among them: a tap on «I have joined» repeated at once gets the answer of the first. The zero value is
// ready.
type Rechecks struct {
	mu   sync.Mutex
	last map[membership]*recheck
}

type recheck struct {
	at     time.Time
	done   chan struct{} // closed when member is told
	member *bool
}

// ask is what ask says of m, or what it said within recheckEvery before now; one that runs is
// waited for, as long as ctx lets. ask outlives the call that started it: others wait for it.
func (r *Rechecks) ask(ctx context.Context, m membership, now time.Time, ask func(ctx context.Context) *bool) *bool {
	c, mine := r.take(m, now)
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

// take is the check of m that counts at now; mine: the caller makes it.
func (r *Rechecks) take(m membership, now time.Time) (c *recheck, mine bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.DeleteFunc(r.last, func(_ membership, c *recheck) bool { return now.Sub(c.at) >= recheckEvery })
	if c, asked := r.last[m]; asked {
		return c, false
	}
	if r.last == nil {
		r.last = map[membership]*recheck{}
	}
	c = &recheck{at: now, done: make(chan struct{})}
	r.last[m] = c
	return c, true
}
