package proxy

import (
	"net/netip"
	"sync"

	"mikan/internal/egress"
)

// gate counts the connections to the proxy, each from its accept on: before that the kernel
// counts them, and holds an address to GatewayConnsPerAddress as well (§10.2).
type gate struct {
	subnet netip.Prefix

	mu    sync.Mutex
	total int
	peers map[netip.Addr]*peer
}

// peer is an address on the bridge with the limits of the installation that has it.
type peer struct {
	connects *egress.Bucket // new CONNECTs
	up, down *egress.Bucket // bytes from the addon and to it

	served, over int // connections, guarded by gate.mu
}

// pass is a connection's place at the gate.
type pass struct {
	peer *peer
	// over: the installation has InstallConns without this one, which is there for its refusal.
	over bool
}

func newGate(subnet netip.Prefix) *gate {
	return &gate{subnet: subnet, peers: map[netip.Addr]*peer{}}
}

// enter lets a connection from addr in; not ok: there is no room to even refuse it, neither at
// this address nor in the process.
func (g *gate) enter(addr netip.Addr) (p pass, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	of := g.of(addr)
	if g.total >= egress.TotalConns || of.served+of.over >= egress.GatewayConnsPerAddress {
		return pass{}, false
	}
	g.total++
	if of.served >= egress.InstallConns {
		of.over++
		return pass{of, true}, true
	}
	of.served++
	return pass{of, false}, true
}

func (g *gate) leave(p pass) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.total--
	if p.over {
		p.peer.over--
	} else {
		p.peer.served--
	}
}

// of is the peer at addr. It stays when its last connection ends, or an addon would have a full
// bucket with every new one. The subnet bounds their number, so the addresses outside it, which
// no installation has, share one. g.mu is held.
func (g *gate) of(addr netip.Addr) *peer {
	if !g.subnet.Contains(addr) {
		addr = netip.Addr{}
	}
	p := g.peers[addr]
	if p == nil {
		p = &peer{
			connects: egress.NewBucket(egress.ConnectsPerSecond, egress.ConnectsPerSecond),
			up:       egress.NewBucket(egress.BytesPerSecond, egress.BytesPerSecond),
			down:     egress.NewBucket(egress.BytesPerSecond, egress.BytesPerSecond),
		}
		g.peers[addr] = p
	}
	return p
}
