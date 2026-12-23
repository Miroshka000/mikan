package billing

import (
	"slices"
	"sync"
	"time"

	"mikan/internal/panel/addons/v3pay"
)

// notices bound the notifications each adapter of protocol v3 is given: a provider that sends all it
// kept at once, or a stranger who knows the address, takes a part of the adapter's lane and of its
// requests to the panel, and never what a buyer's invoice needs of them.
type notices struct {
	mu sync.Mutex
	of map[string]*noticesOf // by adapter
}

type noticesOf struct {
	inHand int
	taken  []time.Time // those of the last second, the oldest first
}

// take gives a place to a notification of the adapter id until done; false: v3pay.WebhooksMax are in
// hand, or v3pay.WebhooksPerSecond were taken within the second before now.
func (n *notices) take(id string, now time.Time) (done func(), ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	of := n.of[id]
	if of == nil {
		if n.of == nil {
			n.of = map[string]*noticesOf{}
		}
		of = &noticesOf{}
		n.of[id] = of
	}
	of.taken = slices.DeleteFunc(of.taken, func(at time.Time) bool { return now.Sub(at) >= time.Second })
	if of.inHand >= v3pay.WebhooksMax || len(of.taken) >= v3pay.WebhooksPerSecond {
		return nil, false
	}
	of.inHand++
	of.taken = append(of.taken, now)
	return func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		of.inHand--
	}, true
}
