package v3index

import (
	"context"
	"errors"
	"sync"
	"time"

	"mikan/internal/panel/addons/spec"
)

// State is how a place stands for the admin.
type State string

const (
	// StateFresh: its index is in force.
	StateFresh State = "fresh"
	// StateStale: its index is out of date. Nothing is installed or updated from it, what is
	// installed runs on (§2.4).
	StateStale State = "stale"
	// StateAbsent: it publishes no index of protocol 3 yet, which is no fault of anybody.
	StateAbsent State = "absent"
	// StateUnread: there is no index of it at hand: it has not been read yet, or could not be.
	StateUnread State = "unread"
)

// PlaceFreshness is how up to date the index of one place is.
type PlaceFreshness struct {
	Place
	State State
	// Document is what is out of date by its name in trust.yaml, of StateStale alone.
	Document string
	// Until is when the index at hand goes, or went, out of date; the zero time for none.
	Until time.Time
	// ReadAt is when it was read last, the zero time when it was not since the panel started.
	ReadAt time.Time
	// Err is why the last read failed, nil when it held: the index before it is in force until
	// its own end all the same. Of a source that has changed its key it is that while no later read has
	// failed for another reason; the source is closed either way (SourceState.NewKey).
	Err error
}

// Freshness is how up to date the indexes are, for the banners of the admin's page.
type Freshness struct {
	// Now is the server's clock: a wrong one makes good documents look out of date.
	Now time.Time
	// Places are the catalog, the registry and then the sources by their id.
	Places []PlaceFreshness
}

// Of is the freshness of one place, StateUnread for one that is not there.
func (f Freshness) Of(at Place) PlaceFreshness {
	for _, p := range f.Places {
		if p.Place == at {
			return p
		}
	}
	return PlaceFreshness{Place: at, State: StateUnread}
}

func (x *Index) freshness(p *place, now time.Time) PlaceFreshness {
	f := PlaceFreshness{Place: p.Place, State: StateUnread}
	f.ReadAt, f.Err = p.cache.Last()
	if f.Err == nil {
		f.Err = p.keyChanged() // known from before the panel started, and nothing was read since
	}
	c := p.atHand()
	if c == nil {
		if errors.Is(f.Err, ErrAbsent) {
			f.State, f.Err = StateAbsent, nil
		}
		return f
	}
	index := c.index()
	f.State, f.Until = StateFresh, index.FreshUntil()
	var stale *spec.InstallError
	if errors.As(index.CheckFresh(now), &stale) {
		f.State, f.Document = StateStale, stale.Value
	}
	return f
}

// await waits until each of places has been read or has failed to, as long as ctx lets it: what
// comes of it is at hand after, and in the freshness.
func (x *Index) await(ctx context.Context, places ...*place) {
	each(len(places), func(i int) { _, _ = x.current(ctx, places[i]) })
}

// each runs f for every number below n, all at once.
func each(n int, f func(i int)) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { f(i) })
	}
	wg.Wait()
}
