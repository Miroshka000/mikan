package egress

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"mikan/internal/panel/safefetch"
)

const (
	// heldNames bounds the names an installation has an answer kept for. A mask lets through as many
	// names as its addon likes; past the bound the oldest answer goes.
	heldNames = 1024
	// addrDialMin is the least time an address of several gets to take the connection.
	addrDialMin = 2 * time.Second
)

// ClosedName is a name of an installation's list that is closed until the end of the UTC day:
// it led to addresses no addon may know too often. Host is the rule of the list, a name or a mask.
type ClosedName struct {
	IID  string `json:"iid"`
	Host string `json:"host"`
}

// NamesOptions are what a Names is built with.
type NamesOptions struct {
	// Lookup resolves a name; nil: the system's resolver.
	Lookup func(ctx context.Context, name string) ([]netip.Addr, error)
	// Closed takes each name as it is closed, for the admin to hear of; nil: nobody does. It is
	// called from Dial and must not wait.
	Closed func(ClosedName)
}

// Names connects installations to the hosts of their lists, for the proxy and for net/fetch.
//
// Who owns a host answers for it in DNS, and a refusal with CodeAddress tells the addon that the
// address is closed. Asked anew for each connection, the owner would go through the internet's
// addresses and learn those of the nodes, which the contract keeps from addons. So an answer is
// kept for NameHold however short its TTL, NameAddrsMax of its addresses count, and a name that
// goes on leading to such addresses is closed for the day, without a look at DNS.
type Names struct {
	o    NamesOptions
	dial func(ctx context.Context, policy safefetch.Policy, address string) (net.Conn, error)

	mu       sync.Mutex
	installs map[string]*installNames
}

// installNames is what Names knows of an installation.
type installNames struct {
	held map[string]*answer // by the name
	// Of the UTC day alone: the rules of the list whose names led to a hidden address, one for each
	// answer that did, and those that are closed for it.
	day    int64
	led    []string
	closed map[string]bool
}

// answer is what DNS said of a name.
type answer struct {
	addrs []netip.Addr
	until time.Time
	led   bool // one of addrs was refused as a hidden one, and counted
}

// NewNames makes a Names. One serves all installations of a process.
func NewNames(o NamesOptions) *Names {
	if o.Lookup == nil {
		o.Lookup = lookupRooted
	}
	if o.Closed == nil {
		o.Closed = func(ClosedName) {}
	}
	return &Names{o: o, installs: map[string]*installNames{},
		dial: func(ctx context.Context, policy safefetch.Policy, address string) (net.Conn, error) {
			return safefetch.Dialer(policy, DialTimeout).DialContext(ctx, "tcp", address)
		}}
}

// Dial connects the installation iid within DialTimeout to a host that Policy.Allow let through as
// to, at port. policy, an AddrPolicy, judges each address as it is dialled. The error wraps
// ErrAddress when the name is closed or an address of it was refused and no other took the
// connection; else it is DNS's or the first of the connections'.
func (n *Names) Dial(ctx context.Context, iid string, to Verdict, port int, policy safefetch.Policy) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, DialTimeout)
	defer cancel()
	rule := cmp.Or(to.Mask, to.Host)
	a, err := n.lookup(ctx, iid, rule, to.Host)
	if err != nil {
		return nil, err
	}
	var refused, failed error
	judge := func(addr netip.Addr) error {
		err := policy(addr)
		if errors.Is(err, errHidden) {
			n.count(iid, rule, a)
		}
		if err != nil {
			refused = err
		}
		return err
	}
	for i, addr := range a.addrs {
		conn, err := n.dialOne(ctx, judge, netip.AddrPortFrom(addr, uint16(port)).String(), len(a.addrs)-i)
		if err == nil {
			return conn, nil
		}
		failed = cmp.Or(failed, err)
	}
	return nil, cmp.Or(refused, failed)
}

// dialOne gives an address its share of the time that is left for left of them.
func (n *Names) dialOne(ctx context.Context, policy safefetch.Policy, address string, left int) (net.Conn, error) {
	if end, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, max(time.Until(end)/time.Duration(left), addrDialMin))
		defer cancel()
	}
	return n.dial(ctx, policy, address)
}

// lookup gives the answer that is kept for host, or DNS's.
func (n *Names) lookup(ctx context.Context, iid, rule, host string) (*answer, error) {
	if a, err := n.kept(iid, rule, host, nil); a != nil || err != nil {
		return a, err
	}
	addrs, err := n.o.Lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if addrs = pick(addrs); len(addrs) == 0 {
		return nil, &net.DNSError{Err: "no address", Name: host, IsNotFound: true}
	}
	return n.kept(iid, rule, host, addrs)
}

// kept gives the answer that is kept for host, or keeps fresh when there is none: of several
// look-ups at once the first one counts for all.
func (n *Names) kept(iid, rule, host string, fresh []netip.Addr) (*answer, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	in := n.of(iid, now)
	if in.closed[rule] {
		return nil, closedBecause("the name led to closed addresses too often today")
	}
	if a := in.held[host]; a != nil && now.Before(a.until) {
		return a, nil
	}
	if fresh == nil {
		return nil, nil
	}
	in.makeRoom(now)
	a := &answer{addrs: fresh, until: now.Add(NameHold)}
	in.held[host] = a
	return a, nil
}

// of is what is known of iid in the day of now; n.mu is held.
func (n *Names) of(iid string, now time.Time) *installNames {
	in := n.installs[iid]
	if in == nil {
		in = &installNames{held: map[string]*answer{}}
		n.installs[iid] = in
	}
	if day := Day(now); in.day != day {
		in.day, in.led, in.closed = day, nil, map[string]bool{}
	}
	return in
}

// makeRoom lets go of the answers that are out of date, and of the oldest one when there are none
// and no more fit.
func (in *installNames) makeRoom(now time.Time) {
	if len(in.held) < heldNames {
		return
	}
	var oldest string
	for host, a := range in.held {
		if !now.Before(a.until) {
			delete(in.held, host)
		} else if oldest == "" || a.until.Before(in.held[oldest].until) {
			oldest = host
		}
	}
	if len(in.held) >= heldNames {
		delete(in.held, oldest)
	}
}

// count notes that a, an answer for a name by rule, led to an address no addon may know: once an
// answer, as asking for it again tells nothing new. From the NameRefusalsMax-th such answer of a
// day on, the rules that led there are closed.
func (n *Names) count(iid, rule string, a *answer) {
	for _, host := range n.lead(iid, rule, a) {
		n.o.Closed(ClosedName{IID: iid, Host: host})
	}
}

// lead is count without the word to the admin: it gives the rules that are closed now.
func (n *Names) lead(iid, rule string, a *answer) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if a.led {
		return nil
	}
	a.led = true
	in := n.of(iid, time.Now())
	in.led = append(in.led, rule)
	if len(in.led) < NameRefusalsMax {
		return nil
	}
	var closed []string
	for _, host := range in.led {
		if !in.closed[host] {
			in.closed[host] = true
			closed = append(closed, host)
		}
	}
	return closed
}

// pick takes NameAddrsMax of the addresses, those of the two families in turn and IPv4 first: a
// server without the one is not held up by it for long.
func pick(addrs []netip.Addr) []netip.Addr {
	var four, six, out []netip.Addr
	for _, a := range addrs {
		switch a = a.Unmap(); {
		case slices.Contains(four, a) || slices.Contains(six, a):
		case a.Is4():
			four = append(four, a)
		default:
			six = append(six, a)
		}
	}
	for i := range max(len(four), len(six)) {
		for _, family := range [][]netip.Addr{four, six} {
			if i < len(family) && len(out) < NameAddrsMax {
				out = append(out, family[i])
			}
		}
	}
	return out
}
