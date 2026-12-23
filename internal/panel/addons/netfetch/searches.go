package netfetch

import (
	"context"
	"runtime"
	"sync"
)

// searchesMax bounds the answers of all installations searched at once: a search keeps a core busy,
// and an addon has the panel make them for a few bytes of traffic each.
const searchesMax = 2

// searches are the searches of the whole panel, never on more than half of the cores.
var searches = newQueue(max(1, min(searchesMax, runtime.GOMAXPROCS(0)/2)))

// queue gives out the places to search an answer. An installation has one at a time and waits for
// the next behind its own searches, so that its answers do not keep the others from theirs.
type queue struct {
	places chan struct{}

	mu       sync.Mutex
	installs map[string]*line
}

// line is where the searches of one installation wait for each other.
type line struct {
	turn    chan struct{}
	waiting int // the one that has the turn among them
}

func newQueue(places int) *queue {
	return &queue{places: make(chan struct{}, places), installs: map[string]*line{}}
}

// enter waits for a place for a search of iid until ctx ends; leave gives it back.
func (q *queue) enter(ctx context.Context, iid string) (leave func(), err error) {
	own := q.join(iid)
	select {
	case own.turn <- struct{}{}:
	case <-ctx.Done():
		q.quit(iid, own)
		return nil, ctx.Err()
	}
	select {
	case q.places <- struct{}{}:
	case <-ctx.Done():
		<-own.turn
		q.quit(iid, own)
		return nil, ctx.Err()
	}
	return func() {
		<-q.places
		<-own.turn
		q.quit(iid, own)
	}, nil
}

func (q *queue) join(iid string) *line {
	q.mu.Lock()
	defer q.mu.Unlock()
	own := q.installs[iid]
	if own == nil {
		own = &line{turn: make(chan struct{}, 1)}
		q.installs[iid] = own
	}
	own.waiting++
	return own
}

func (q *queue) quit(iid string, own *line) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if own.waiting--; own.waiting == 0 {
		delete(q.installs, iid)
	}
}
