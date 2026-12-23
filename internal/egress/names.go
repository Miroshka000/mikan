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
	// failureHold is how long a name DNS had no address for is not asked for again.
	failureHold = 5 * time.Second
)

// ClosedName is a name of an installation's list that led to an address no addon may know. A host in
// good faith does not, so it is closed to new answers of DNS until the end of the UTC day. Host is
// the rule of the list, a name or a mask.
type ClosedName struct {
	IID  string `json:"iid"`
	Host string `json:"host"`
}

// errNameClosed refuses a name that is closed for the day.
var errNameClosed = closedBecause("the name led to hidden addresses too often today")

// NamesOptions are what a Names is built with.
type NamesOptions struct {
	// Lookup resolves a name; nil: the system's resolver.
	Lookup func(ctx context.Context, name string) ([]netip.Addr, error)
	// Dial connects to address, an address and a port, which policy judges first; nil:
	// safefetch.Dialer's.
	Dial func(ctx context.Context, policy safefetch.Policy, address string) (net.Conn, error)
	// Closed takes a name the first time in a day it leads there, for the admin to hear of; nil:
	// nobody does. It is called from Dial and must not wait.
	Closed func(ClosedName)
}

// Names connects installations to the hosts of their lists, for the proxy and for net/fetch.
//
// Who owns a host answers for it in DNS, and a refusal with CodeAddress tells the addon that the
// address is closed. Asked anew for each connection, the owner would go through the internet's
// addresses and learn those of the nodes, which the contract keeps from addons. So an answer is
// kept for NameHold however short its TTL, and NameAddrsMax of its addresses count. One that led to
// such an address is the name's last until the day ends: a name finds one a day, and the admin hears
// of the first. After NameRefusalsMax of them in an installation, the names they were for are closed
// with all their addresses.
//
// A question to DNS goes on when the client that asked it hangs up: the answer may have cost a lot of
// the processor, and it is to be there for the next.
type Names struct {
	o NamesOptions

	mu       sync.Mutex
	installs map[string]*installNames
}

// installNames is what Names knows of an installation.
type installNames struct {
	held   map[string]*answer // by the name
	asking int                // the questions to DNS under way
	// The rules of the list whose names led to a hidden address on the UTC day, one for each answer
	// that did.
	day int64
	led []string
}

// closed says whether rule is closed for the day.
func (in *installNames) closed(rule string) bool {
	return len(in.led) >= NameRefusalsMax && slices.Contains(in.led, rule)
}

// answer is what DNS said of a name, or is about to say.
type answer struct {
	came  chan struct{} // closed once addrs and err are there, which do not change after
	addrs []netip.Addr
	err   error
	// Guarded by Names.mu.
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
	if o.Dial == nil {
		o.Dial = func(ctx context.Context, policy safefetch.Policy, address string) (net.Conn, error) {
			return safefetch.Dialer(policy, DialTimeout).DialContext(ctx, "tcp", address)
		}
	}
	return &Names{o: o, installs: map[string]*installNames{}}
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
		err := n.stillOpen(iid, rule) // another of its names may have closed the mask meanwhile
		if err == nil {
			err = policy(addr)
		}
		if errors.Is(err, errHidden) && n.lead(iid, rule, to.Host, a) {
			n.o.Closed(ClosedName{IID: iid, Host: rule})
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
	return n.o.Dial(ctx, policy, address)
}

// lookup gives the answer that is kept for host, or waits for DNS's.
func (n *Names) lookup(ctx context.Context, iid, rule, host string) (*answer, error) {
	a, err := n.kept(ctx, iid, rule, host)
	if err != nil {
		return nil, err
	}
	select {
	case <-a.came:
		return a, a.err
	case <-ctx.Done():
		return nil, &net.DNSError{Err: ctx.Err().Error(), Name: host, IsTimeout: errors.Is(ctx.Err(), context.DeadlineExceeded)}
	}
}

// kept gives the answer that is kept for host, or one DNS is being asked for from now on: of several
// look-ups at once the first one asks for all.
func (n *Names) kept(ctx context.Context, iid, rule, host string) (*answer, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	in := n.of(iid, now)
	if in.closed(rule) {
		return nil, errNameClosed
	}
	if a := in.held[host]; a != nil && now.Before(a.until) {
		return a, nil
	}
	if in.asking >= InstallConns { // most of them for clients that hung up
		return nil, &net.DNSError{Err: "too many names are asked for at once", Name: host, IsTemporary: true}
	}
	in.makeRoom(now)
	a := &answer{came: make(chan struct{}), until: now.Add(NameHold)}
	in.held[host] = a
	in.asking++
	go n.ask(context.WithoutCancel(ctx), in, host, a)
	return a, nil
}

// ask brings what DNS says of host into a.
func (n *Names) ask(ctx context.Context, in *installNames, host string, a *answer) {
	ctx, cancel := context.WithTimeout(ctx, DialTimeout)
	defer cancel()
	addrs, err := n.o.Lookup(ctx, host)
	addrs = pick(addrs)
	hold := NameHold
	if err == nil && len(addrs) == 0 {
		err = &net.DNSError{Err: "no address", Name: host, IsNotFound: true}
	}
	if err != nil {
		hold = failureHold
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	in.asking--
	a.addrs, a.err, a.until = addrs, err, time.Now().Add(hold)
	close(a.came)
}

// stillOpen refuses a rule that is closed for the day.
func (n *Names) stillOpen(iid, rule string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.of(iid, time.Now()).closed(rule) {
		return errNameClosed
	}
	return nil
}

// of is what is known of iid in the day of now; n.mu is held.
func (n *Names) of(iid string, now time.Time) *installNames {
	in := n.installs[iid]
	if in == nil {
		in = &installNames{held: map[string]*answer{}}
		n.installs[iid] = in
	}
	if day := Day(now); in.day != day {
		in.day, in.led = day, nil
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

// lead notes that a, the answer for host by rule, led to an address no addon may know: once an
// answer, as asking for it again tells nothing new. From then on a stands for the rest of the day. It
// says whether rule led there for the first time today.
func (n *Names) lead(iid, rule, host string, a *answer) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if a.led {
		return false
	}
	a.led = true
	now := time.Now()
	in := n.of(iid, now)
	if dayEnd := time.Unix(in.day+daySeconds, 0); a.until.Before(dayEnd) {
		a.until = dayEnd
	}
	in.held[host] = a // it may have run out while it was dialled, and another have come
	first := !slices.Contains(in.led, rule)
	in.led = append(in.led, rule)
	return first
}

// pick takes NameAddrsMax of the addresses, those of the two families in turn and IPv4 first: a
// server without the one is not held up by it for long.
func pick(addrs []netip.Addr) []netip.Addr {
	var four, six, out []netip.Addr
	for _, a := range addrs {
		switch a = a.Unmap(); {
		case slices.Contains(four, a) || slices.Contains(six, a):
		case a.Is4() && len(four) < NameAddrsMax:
			four = append(four, a)
		case a.Is6() && len(six) < NameAddrsMax:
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
