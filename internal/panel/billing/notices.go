package billing

import (
	"sync"

	"mikan/internal/panel/addons/v3pay"
)

// noticesInHand counts the notifications in hand of each adapter of protocol v3, whose items share
// one bounded lane: a provider that sends all it kept at once, or a stranger who knows the address,
// takes a part of the lane and never the buyers' place in it.
type noticesInHand struct {
	mu sync.Mutex
	of map[string]int // by adapter; one with none is not there
}

// take gives a place to a notification of the adapter id until done; false: v3pay.WebhooksMax are in
// hand.
func (n *noticesInHand) take(id string) (done func(), ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.of[id] >= v3pay.WebhooksMax {
		return nil, false
	}
	if n.of == nil {
		n.of = map[string]int{}
	}
	n.of[id]++
	return func() { n.leave(id) }, true
}

func (n *noticesInHand) leave(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.of[id]--; n.of[id] == 0 {
		delete(n.of, id)
	}
}
