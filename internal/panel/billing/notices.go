package billing

import (
	"maps"
	"net/netip"
	"slices"
	"sync"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/auth"
)

// notices bound the notifications each adapter of protocol v3 is given: a provider that sends all it
// kept at once, or a stranger who knows the address, takes a part of the adapter's lane and of its
// requests to the panel, and never what a buyer's invoice needs of them. One sender takes a part of that
// part: for a method that learns of a payment from its notification alone, one a stranger's flood keeps
// out is a payment lost.
type notices struct {
	mu sync.Mutex
	of map[string]*noticesOf // by adapter
}

type noticesOf struct {
	inHand  []string             // the sender of each
	taken   []noticeTaken        // those of the last second
	refused map[string]time.Time // by sender, when the adapter last refused one of v3pay.WebhookRefusedFor
}

type noticeTaken struct {
	from string
	at   time.Time
}

// take gives a place to a notification of the adapter id from the address ip until done, which is told
// whether the adapter refused it; false: as many as v3pay allows are in hand, or were taken within the
// last second, of all senders or of this one.
func (n *notices) take(id, ip string, clock func() time.Time) (done func(refused bool), ok bool) {
	from, now := noticeSender(ip), clock()
	n.mu.Lock()
	defer n.mu.Unlock()
	of := n.of[id]
	if of == nil {
		if n.of == nil {
			n.of = map[string]*noticesOf{}
		}
		of = &noticesOf{refused: map[string]time.Time{}}
		n.of[id] = of
	}
	of.forget(now)
	if !of.room(from) {
		return nil, false
	}
	of.inHand = append(of.inHand, from)
	of.taken = append(of.taken, noticeTaken{from, now})
	return func(refused bool) {
		n.mu.Lock()
		defer n.mu.Unlock()
		i := slices.Index(of.inHand, from)
		of.inHand = slices.Delete(of.inHand, i, i+1)
		if refused && from != "" {
			of.refused[from] = clock()
		}
	}, true
}

// forget drops what no longer counts, so that no more senders are kept than were given a place lately.
func (of *noticesOf) forget(now time.Time) {
	of.taken = slices.DeleteFunc(of.taken, func(t noticeTaken) bool { return now.Sub(t.at) >= time.Second })
	maps.DeleteFunc(of.refused, func(_ string, at time.Time) bool { return now.Sub(at) >= v3pay.WebhookRefusedFor })
}

// room: one more from the sender goes by the bounds of all, and by a sender's own if it is known.
func (of *noticesOf) room(from string) bool {
	if len(of.inHand) >= v3pay.WebhooksMax || len(of.taken) >= v3pay.WebhooksPerSecond {
		return false
	}
	if from == "" {
		return true
	}
	perSecond := v3pay.WebhooksPerSecondOfAddress
	if _, refused := of.refused[from]; refused {
		perSecond = v3pay.WebhooksPerSecondOfRefused
	}
	inHand, taken := 0, 0
	for _, other := range of.inHand {
		if other == from {
			inHand++
		}
	}
	for _, t := range of.taken {
		if t.from == from {
			taken++
		}
	}
	return inHand < v3pay.WebhooksMaxOfAddress && taken < perSecond
}

// noticeSender is what the notifications from the address ip are counted as (auth.ClientKey), "" when it
// does not tell one sender from another: an address of this server's own network is of a proxy the panel
// was not told to trust, or of Docker's NAT, and the provider comes from it as a stranger does.
func noticeSender(ip string) string {
	if a, err := netip.ParseAddr(ip); err != nil || !netaddr.IsPublic(a) {
		return ""
	}
	return auth.ClientKey(ip)
}
