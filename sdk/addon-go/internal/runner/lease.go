package runner

import (
	"context"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// lease is a lease kept alive while its items are handled.
type lease struct {
	mu   sync.Mutex
	ends time.Time
	stop context.CancelFunc
	done chan struct{}
}

// keep extends a lease that ends at ends each time half of it has passed, until release or until
// longest from now, past which the panel extends nothing. lost, unless nil, is called when an
// extension fails and the lease is to be given up.
func (r *Runner) keep(id string, ends time.Time, longest time.Duration, lost func()) *lease {
	ctx, cancel := context.WithTimeout(r.work, longest)
	l := &lease{ends: ends, stop: cancel, done: make(chan struct{})}
	whole := time.Until(ends)
	go func() {
		defer close(l.done)
		for {
			if transport.Sleep(ctx, time.Until(l.end())/2) != nil {
				return
			}
			left, err := r.extend(ctx, id, whole)
			switch {
			case err == nil && left > 0:
				l.mu.Lock()
				l.ends = time.Now().Add(left)
				l.mu.Unlock()
				if left <= whole/2 {
					return // the lease has lived as long as the lane lets it
				}
			case ctx.Err() == nil:
				r.log.Warn("a lease is not extended", "reason", err)
				if lost != nil {
					lost()
				}
				return
			}
		}
	}()
	return l
}

func (l *lease) end() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ends
}

// release stops the extensions and gives when the lease ends by itself.
func (l *lease) release() time.Time {
	l.stop()
	<-l.done
	return l.end()
}
