package api

import (
	"context"
	"sync"
	"time"
)

const (
	// largeBodiesAtOnce are the bodies past addonShortBodyMax the panel decodes at once, of one
	// installation no more than one: bodyShapeFault bounds what huma has to say of a body, and not what
	// the schema leaves free. A MiB of small objects there takes some 70 MiB, and the container has 1 GiB.
	largeBodiesAtOnce = 2
	// largeBodyWait is how long one waits for its turn: decoding a MiB takes under a second.
	largeBodyWait = 5 * time.Second
	// largeBodiesLimit names the limit in a refusal (rate_limited's value).
	largeBodiesLimit = "large_bodies"
)

// bodySlots are the turns of the large bodies. An installation waits in the panel's line with one
// body at a time, so the bodies of one do not stand before another's. It holds a line for each
// installation that sent a large body, as the panel is one process.
type bodySlots struct {
	mu  sync.Mutex
	all chan struct{}
	own map[string]chan struct{}
}

func (s *bodySlots) lines(iid string) (own, all chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.all == nil {
		s.all, s.own = make(chan struct{}, largeBodiesAtOnce), map[string]chan struct{}{}
	}
	if s.own[iid] == nil {
		s.own[iid] = make(chan struct{}, 1)
	}
	return s.own[iid], s.all
}

// take waits for the turn of a body of iid; release, called any number of times, ends it. false: the
// turn has not come in largeBodyWait, or ctx ended.
func (s *bodySlots) take(ctx context.Context, iid string) (release func(), ok bool) {
	own, all := s.lines(iid)
	ctx, cancel := context.WithTimeout(ctx, largeBodyWait)
	defer cancel()
	select {
	case own <- struct{}{}:
	case <-ctx.Done():
		return nil, false
	}
	select {
	case all <- struct{}{}:
	case <-ctx.Done():
		<-own
		return nil, false
	}
	return sync.OnceFunc(func() { <-all; <-own }), true
}
