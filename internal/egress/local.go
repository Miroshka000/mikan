package egress

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	// interfacesEvery is how old the list of this server's addresses may be at a connection.
	interfacesEvery = 5 * time.Second
	// namesEvery is how often the panel's names are resolved, nameTimeout how long one may take.
	namesEvery  = time.Minute
	nameTimeout = 5 * time.Second
)

// Options are what a Local is built with.
type Options struct {
	// Subnet is the subnet of the addons' bridge; the zero Prefix is none.
	Subnet netip.Prefix
	// Names are the panel's names as the policy in force has them (Policy.PanelNames), whose
	// addresses are closed; nil: none.
	Names func() []string
	// Lookup resolves a name; nil: the system's resolver.
	Lookup func(ctx context.Context, name string) ([]netip.Addr, error)
	// Interfaces are the addresses of this server's interfaces; nil: net.InterfaceAddrs.
	Interfaces func() ([]net.Addr, error)
	// Log takes the names that do not resolve; nil: slog's default.
	Log *slog.Logger
	// Allowed lets an address through before every other rule: tests alone set it, for the
	// 127.0.0.1 their servers listen on. Neither the environment nor a setting reaches it.
	Allowed func(netip.Addr) bool
}

// Local knows the addresses that are this server's own. A connection to one of them does not
// leave the server: it goes by the loopback, past the firewall, to whatever listens there, and a
// panel without a domain shows its certificate to any name. So every address of every interface
// is closed, IPv6 and second ones too, and with them the addresses the panel's names lead to,
// for a server that stands behind a NAT.
type Local struct {
	o Options

	mu     sync.Mutex
	own    map[netip.Addr]bool // the interfaces' addresses, as plain gives them
	readAt time.Time           // when own was read; the zero Time: never
	named  map[string][]netip.Addr

	failing map[string]bool // names that did not resolve last time: Run alone reads it
}

// NewLocal knows the interfaces at once and the panel's names once Run has resolved them.
func NewLocal(o Options) *Local {
	if o.Names == nil {
		o.Names = func() []string { return nil }
	}
	if o.Lookup == nil {
		o.Lookup = lookupRooted
	}
	if o.Interfaces == nil {
		o.Interfaces = net.InterfaceAddrs
	}
	o.Log = cmp.Or(o.Log, slog.Default())
	return &Local{o: o}
}

// lookupRooted asks for the name as a whole: without the final dot the resolver would try it in
// the search domains of resolv.conf as well.
func lookupRooted(ctx context.Context, name string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", name+".")
}

// Run resolves the panel's names, at once and then every minute, until ctx ends.
func (l *Local) Run(ctx context.Context) {
	t := time.NewTicker(namesEvery)
	defer t.Stop()
	for {
		l.resolveNames(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// resolveNames asks for every name of the panel. One that does not resolve keeps its last
// answer: an outage of DNS must not open an address that was closed.
func (l *Local) resolveNames(ctx context.Context) {
	named, failing := map[string][]netip.Addr{}, map[string]bool{}
	for _, name := range l.o.Names() {
		addrs, err := l.lookup(ctx, name)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			addrs = l.lastAnswer(name)
			if !l.failing[name] { // once, not every minute: a former domain may never resolve again
				l.o.Log.Warn("egress: a name of the panel does not resolve", "name", name, "kept", len(addrs), "err", err)
			}
			failing[name] = true
		}
		named[name] = addrs
	}
	l.failing = failing
	l.mu.Lock()
	defer l.mu.Unlock()
	l.named = named
}

func (l *Local) lastAnswer(name string) []netip.Addr {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.named[name]
}

func (l *Local) lookup(ctx context.Context, name string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, nameTimeout)
	defer cancel()
	addrs, err := l.o.Lookup(ctx, name)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, plain(a))
	}
	return out, nil
}

func (l *Local) allowed(a netip.Addr) bool { return l.o.Allowed != nil && l.o.Allowed(a) }

// check refuses a, in its plain form, when it is this server's, or when the server's addresses
// cannot be read.
func (l *Local) check(a netip.Addr) error {
	if l.o.Subnet.Contains(a) {
		return fmt.Errorf("%w: on the addons' bridge", ErrAddress)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.readInterfaces(time.Now()); err != nil {
		return fmt.Errorf("%w: this server's own addresses are not known: %w", ErrAddress, err)
	}
	if l.own[a] {
		return fmt.Errorf("%w: this server's own", ErrAddress)
	}
	for _, addrs := range l.named {
		for _, n := range addrs {
			if n == a {
				return fmt.Errorf("%w: the panel's", ErrAddress)
			}
		}
	}
	return nil
}

// readInterfaces reads the list again once it is interfacesEvery old; l.mu is held.
func (l *Local) readInterfaces(now time.Time) error {
	if !l.readAt.IsZero() && now.Sub(l.readAt) < interfacesEvery {
		return nil
	}
	addrs, err := l.o.Interfaces()
	if err != nil {
		return err
	}
	own := make(map[netip.Addr]bool, len(addrs))
	for _, addr := range addrs {
		var ip net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if a, ok := netip.AddrFromSlice(ip); ok {
			own[plain(a)] = true
		}
	}
	l.own, l.readAt = own, now
	return nil
}
