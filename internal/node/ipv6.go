package node

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
)

// IPv6 on the node's server: whether it can listen over IPv6 at all (the relay then takes
// both families, so another node may come over IPv6), its public IPv6 address and whether
// the internet answers over it, which the panel weighs when it picks how nodes reach each
// other.

const (
	// ipv6Fresh is how long a look at the node's IPv6 stands: the panel asks for the health
	// every few seconds, the node looks again only this often.
	ipv6Fresh = 10 * time.Minute
	// ipv6Wait bounds one look: a connect to each probe in turn.
	ipv6Wait = 10 * time.Second
	// ipv6DialWait bounds the connect to one probe.
	ipv6DialWait = 4 * time.Second
)

// ipv6Probes are where a look connects over IPv6: the public resolvers of Cloudflare and
// Google on their HTTPS port. A TCP connect alone, nothing is sent.
var ipv6Probes = []string{"[2606:4700:4700::1111]:443", "[2001:4860:4860::8888]:443"}

// canListenIPv6 says whether the server listens on "::" the way the core will: not where
// IPv6 is off in its kernel (ipv6.disable=1), which makes no socket of the family at all
// (EAFNOSUPPORT). Looked at once; tests put their answer here.
var canListenIPv6 = sync.OnceValue(func() bool {
	ln, err := net.Listen("tcp", "[::]:0")
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
})

// relayListen is where the relay listens: every address of both families ("::", which the
// core opens as one socket for IPv4 and IPv6), or of IPv4 alone on a server without IPv6.
func relayListen() string {
	if canListenIPv6() {
		return "::"
	}
	return "0.0.0.0"
}

// ipv6Watch keeps the node's last look at its IPv6 for Health. A look older than ipv6Fresh
// starts a new one in the background and the old one is answered meanwhile: Health never
// waits on a dial.
type ipv6Watch struct {
	last    atomic.Pointer[nodeapi.IPv6Status]
	looking atomic.Bool
	// addrs are the server's public addresses and dial connects over IPv6; nil: the real
	// ones (interfaceAddrs, a TCP connect).
	addrs func() ([]netip.Addr, error)
	dial  func(ctx context.Context, addr string) error
}

// status is the last look, nil before the first one is done; a stale one is looked at anew.
func (w *ipv6Watch) status() *nodeapi.IPv6Status {
	s := w.last.Load()
	if (s == nil || time.Since(s.CheckedAt) >= ipv6Fresh) && w.looking.CompareAndSwap(false, true) {
		go func() {
			defer w.looking.Store(false)
			ctx, cancel := context.WithTimeout(context.Background(), ipv6Wait)
			defer cancel()
			w.lookNow(ctx)
		}()
	}
	return s
}

// lookNow looks at the node's IPv6 at once and keeps the answer.
func (w *ipv6Watch) lookNow(ctx context.Context) nodeapi.IPv6Status {
	s := nodeapi.IPv6Status{CheckedAt: time.Now()}
	if a, ok := w.publicIPv6(); ok {
		s.Addr = a.String()
		for _, p := range ipv6Probes {
			if s.OK = w.connect(ctx, p) == nil; s.OK {
				break
			}
		}
	}
	w.last.Store(&s)
	return s
}

// publicIPv6 is the server's first public IPv6 address: not loopback, link-local (fe80::/10)
// or a private one (fc00::/7); false when it has none.
func (w *ipv6Watch) publicIPv6() (netip.Addr, bool) {
	read := w.addrs
	if read == nil {
		read = interfaceAddrs
	}
	addrs, err := read()
	if err != nil {
		return netip.Addr{}, false
	}
	for _, a := range addrs {
		if a.Is6() && !a.Is4In6() && a.Zone() == "" && netaddr.IsPublic(a) {
			return a, true
		}
	}
	return netip.Addr{}, false
}

func (w *ipv6Watch) connect(ctx context.Context, addr string) error {
	if w.dial != nil {
		return w.dial(ctx, addr)
	}
	ctx, cancel := context.WithTimeout(ctx, ipv6DialWait)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp6", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

// ipv6DiagItem is a look at the node's IPv6 as a line of its diagnosis: no public address is
// nothing to fix (many servers have none), an address the internet does not answer over is.
func ipv6DiagItem(s nodeapi.IPv6Status) nodeapi.DiagItem {
	switch {
	case s.Addr == "":
		return nodeapi.DiagItem{ID: "ipv6", Status: nodeapi.CheckSkip, Code: "none"}
	case !s.OK:
		return nodeapi.DiagItem{ID: "ipv6", Status: nodeapi.CheckWarn, Code: "unreachable", Params: map[string]string{"addr": s.Addr}}
	}
	return nodeapi.DiagItem{ID: "ipv6", Status: nodeapi.CheckOK, Params: map[string]string{"addr": s.Addr}}
}
