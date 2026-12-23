package addons

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"mikan/internal/fsutil"
)

// The signed documents the panel reads from the network: the official catalog and the registry of
// community addons, each of protocol 2 (this package) and of protocol 3 (v3index, with the
// sources): one cache for them all.

const (
	// DocFresh is how long a document is used before it is fetched again.
	DocFresh = 10 * time.Minute
	// DocRetry is how long after a failed fetch the network is left alone: the copy at hand
	// is used meanwhile, and the pages that read it do not wait on GitHub each time.
	DocRetry = time.Minute
)

// Within says whether at and now are less than d apart. now may be a moment before at, that of a
// caller who waited for the fetch another one began after him; a clock that was moved back by more
// than d keeps nothing fresh for as long as it went back.
func Within(d time.Duration, at, now time.Time) bool { return now.Sub(at).Abs() < d }

// ErrRolledBack refuses a document older than one the panel has seen: an index put back
// from before would bring back an addon the registry revoked since.
var ErrRolledBack = errors.New("addons: the signed document is older than the one seen before")

// SignedCache keeps one signed document between fetches, or several that are read as one. One
// fetch runs at a time and every caller waits for it; a failed fetch gives the copy at hand, if
// any. The zero value is an empty cache.
type SignedCache[T any] struct {
	// Order refuses next when it is older than the document at hand (have, nil before the first
	// one) or than the newest one seen before: by the date the documents of protocol 2 tell
	// (byDate). nil leaves the order to the fetch: those of protocol 3 go by seq, which is
	// compared where their signature is checked (v3trust.Seen).
	Order func(next T, have *T) error

	mu     sync.Mutex
	val    *T
	at     time.Time // when val was fetched
	failAt time.Time // when the last fetch failed
	err    error     // why
	flight *flight
}

// flight is a fetch under way. err is how it went, once done is closed.
type flight struct {
	done chan struct{}
	err  error
}

// Get is the document: the one at hand while it is fresh (or the network failed lately),
// else a fresh one from fetch.
//
// The fetch does not belong to the caller that started it, as a source's does not
// (sources.go): a caller that leaves (the admin left the page before GitHub answered) stops
// waiting, the fetch goes on for the others and the next ask, and a cancellation is never
// kept as the network's failure. The client's own timeout bounds it.
func (d *SignedCache[T]) Get(ctx context.Context, now time.Time, fetch func(context.Context) (T, error)) (T, error) {
	for {
		d.mu.Lock()
		switch {
		case d.val != nil && Within(DocFresh, d.at, now):
			v := *d.val
			d.mu.Unlock()
			return v, nil
		case d.err != nil && Within(DocRetry, d.failAt, now):
			v, err := d.stale()
			d.mu.Unlock()
			return v, err
		}
		under := d.fly(ctx, now, fetch)
		d.mu.Unlock()
		select {
		case <-under.done:
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
}

// Refresh fetches the document now, however fresh the one at hand is, or waits for the fetch
// under way, and says how it went: the copy at hand stays when it failed.
func (d *SignedCache[T]) Refresh(ctx context.Context, now time.Time, fetch func(context.Context) (T, error)) error {
	d.mu.Lock()
	under := d.fly(ctx, now, fetch)
	d.mu.Unlock()
	select {
	case <-under.done:
		return under.err // d.err may be that of a later one by now
	case <-ctx.Done():
		return ctx.Err()
	}
}

// fly is the fetch under way, a new one when there is none. The caller holds mu.
func (d *SignedCache[T]) fly(ctx context.Context, now time.Time, fetch func(context.Context) (T, error)) *flight {
	if d.flight == nil {
		d.flight = &flight{done: make(chan struct{})}
		go d.refresh(context.WithoutCancel(ctx), now, fetch, d.flight)
	}
	return d.flight
}

// refresh runs one fetch for whoever waits for under and keeps how it went: the document, or
// the failure, which the copy at hand covers for DocRetry.
func (d *SignedCache[T]) refresh(ctx context.Context, now time.Time, fetch func(context.Context) (T, error), under *flight) {
	v, err := fetch(ctx)
	if err == nil && d.Order != nil {
		err = d.Order(v, d.Known())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.err, d.failAt = err, now
	} else {
		d.val, d.at, d.err = &v, now, nil
	}
	d.flight, under.err = nil, err
	close(under.done)
}

// stale is the copy at hand after a failed fetch: no error with one, the failure without.
// The caller holds mu.
func (d *SignedCache[T]) stale() (T, error) {
	if d.val != nil {
		return *d.val, nil
	}
	var zero T
	return zero, d.err
}

// Known is the document fetched last, however old; nil before the first fetch.
func (d *SignedCache[T]) Known() *T {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.val == nil {
		return nil
	}
	v := *d.val
	return &v
}

// Last is when the document at hand was fetched, the zero time for none and for one that was put
// in, and why the last fetch failed, nil when it held.
func (d *SignedCache[T]) Last() (at time.Time, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.at, d.err
}

// Put gives an empty cache what the panel kept from before it was restarted: it is at hand while
// the network is down, and due to be fetched anew.
func (d *SignedCache[T]) Put(v T) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.val == nil {
		d.val = &v
	}
}

// Reset forgets the document (another address to read it from).
func (d *SignedCache[T]) Reset() {
	d.mu.Lock()
	d.val, d.err = nil, nil
	d.mu.Unlock()
}

// byDate orders the documents of protocol 2, which tell when they were updated: none is taken
// that is older than the one at hand or than the newest seen under name, whose date is kept in
// the file seen across restarts ("" keeps none).
func byDate[T any](name, seen string, updated func(T) time.Time) func(next T, have *T) error {
	return func(next T, have *T) error {
		date := updated(next)
		if have != nil && date.Before(updated(*have)) {
			return ErrRolledBack
		}
		if seen == "" {
			return nil
		}
		return newestSeen(seen, name, date)
	}
}

// seenMu orders the writes of the seen file between documents.
var seenMu sync.Mutex

// newestSeen refuses a date older than the newest seen for the document name and keeps a newer
// one in the file seen: a small JSON object of dates by name; one that cannot be read starts over.
func newestSeen(seen, name string, date time.Time) error {
	seenMu.Lock()
	defer seenMu.Unlock()
	dates := map[string]time.Time{}
	if raw, err := os.ReadFile(seen); err == nil {
		_ = json.Unmarshal(raw, &dates)
	}
	if date.Before(dates[name]) {
		return ErrRolledBack
	}
	if !date.After(dates[name]) {
		return nil
	}
	dates[name] = date
	raw, err := json.Marshal(dates)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(seen), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(seen, raw, 0o600)
}
