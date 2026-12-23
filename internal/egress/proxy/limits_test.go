package proxy

import (
	"net/netip"
	"testing"

	"mikan/internal/egress"
)

var (
	addrA    = netip.MustParseAddr("172.30.0.7")
	addrB    = netip.MustParseAddr("172.30.0.8")
	outsider = netip.MustParseAddr("203.0.113.9")
)

// An installation has its connections to itself: the ones over them are told so, those past the
// gateway's limit are not taken at all, and its neighbour does not notice.
func TestGateOfAnAddress(t *testing.T) {
	g := newGate(netip.MustParsePrefix("172.30.0.0/24"))
	var served, over []pass
	for i := range egress.GatewayConnsPerAddress {
		p, ok := g.enter(addrA)
		if !ok || p.over != (i >= egress.InstallConns) {
			t.Fatalf("connection %d: over %v, taken %v", i+1, p.over, ok)
		}
		if p.over {
			over = append(over, p)
		} else {
			served = append(served, p)
		}
	}
	if _, ok := g.enter(addrA); ok {
		t.Error("a connection past the gateway's limit is taken")
	}
	if p, ok := g.enter(addrB); !ok || p.over {
		t.Error("the neighbour is held up")
	}
	// Those that wait for their refusal take no place of the ones that are served.
	g.leave(served[0])
	if p, ok := g.enter(addrA); !ok || p.over {
		t.Error("a place that was left is not free")
	}
	g.leave(over[0])
	if p, ok := g.enter(addrA); !ok || !p.over {
		t.Error("the place of a refused one serves another")
	}
}

// The process has its limit whoever comes, and no installation gets near it alone.
func TestGateOfTheProcess(t *testing.T) {
	g := newGate(netip.MustParsePrefix("172.30.0.0/16"))
	var last pass
	for i, addr := 0, netip.MustParseAddr("172.30.1.0"); i < egress.TotalConns; i++ {
		if i%egress.InstallConns == 0 {
			addr = addr.Next()
		}
		p, ok := g.enter(addr)
		if !ok || p.over {
			t.Fatalf("connection %d is not served", i+1)
		}
		last = p
	}
	if _, ok := g.enter(addrA); ok {
		t.Error("a connection past the process's limit is taken")
	}
	g.leave(last)
	if _, ok := g.enter(addrA); !ok {
		t.Error("a place that was left is not free")
	}
	if most := egress.GatewayConnsPerAddress; most*2 > egress.TotalConns {
		t.Errorf("one address may take %d of %d", most, egress.TotalConns)
	}
}

// The gate remembers an address of the bridge, whose number the subnet bounds, and all the others
// as one: an address that connects again finds its limits as it left them.
func TestGateRemembers(t *testing.T) {
	g := newGate(netip.MustParsePrefix("172.30.0.0/24"))
	first, _ := g.enter(addrA)
	g.leave(first)
	if again, _ := g.enter(addrA); again.peer != first.peer {
		t.Error("an address starts anew with every connection")
	}
	for a := outsider; a != outsider.Next().Next().Next(); a = a.Next() {
		p, ok := g.enter(a)
		if !ok {
			t.Fatalf("%s is not taken", a)
		}
		g.leave(p)
	}
	if n := len(g.peers); n != 2 {
		t.Errorf("%d addresses are remembered, want the one of the bridge and one for the rest", n)
	}
}
