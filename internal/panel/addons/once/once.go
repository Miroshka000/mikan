// Package once keeps what is worked out from the documents of the addons. To read a manifest and to
// match the patterns of its author takes up to a second of a processor, and it is the addon, or its
// page, that chooses how often the panel is asked for what comes of it.
package once

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// keysMax bounds the keys a Latest remembers: an installation that is removed leaves its own
	// behind, and past the bound all are worked out anew.
	keysMax = 64
	// workTimeout bounds one working out. It has a context of its own: the request that started it may
	// go away, those that wait for the same stay.
	workTimeout = 30 * time.Second
)

// Latest is a value for each key, worked out once for each version of what it comes from, however many
// ask at the same time. It keeps the version asked for last. The zero Latest is ready to use.
type Latest[V any] struct {
	flights singleflight.Group
	mu      sync.Mutex // guards kept alone, never the work
	kept    map[string]versioned[V]
}

type versioned[V any] struct {
	version string
	value   V
}

// Get is the value of key at version: the one kept, or what work gives. Many hold it at once, so it is
// read alone. An error of work is of those who waited for it, and is not kept. A caller waits while
// its own ctx lasts.
func (l *Latest[V]) Get(ctx context.Context, key, version string, work func(context.Context) (V, error)) (V, error) {
	if v, ok := l.keptAt(key, version); ok {
		return v, nil
	}
	done := l.flights.DoChan(key+"\x00"+version, func() (any, error) {
		// One that looked before the value was kept may come after its flight is over.
		if v, ok := l.keptAt(key, version); ok {
			return v, nil
		}
		return l.workOut(key, version, work)
	})
	var none V
	select {
	case <-ctx.Done():
		return none, ctx.Err()
	case r := <-done:
		if r.Err != nil {
			return none, r.Err
		}
		return r.Val.(V), nil
	}
}

// workOut runs on singleflight's goroutine, out of net/http's reach: a panic there would end the
// panel, so it fails this work alone, with its stack for the log.
func (l *Latest[V]) workOut(key, version string, work func(context.Context) (V, error)) (v V, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("once: panic: %v\n%s", p, debug.Stack())
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), workTimeout)
	defer cancel()
	if v, err = work(ctx); err != nil {
		return v, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.kept == nil || len(l.kept) >= keysMax {
		l.kept = map[string]versioned[V]{}
	}
	l.kept[key] = versioned[V]{version: version, value: v}
	return v, nil
}

func (l *Latest[V]) keptAt(key, version string) (V, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept, ok := l.kept[key]
	return kept.value, ok && kept.version == version
}
