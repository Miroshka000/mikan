package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/panel/safefetch"
)

// owner is the DNS of an addon's author: he answers each question for his names with the next
// addresses of the ones he wants to know about.
type owner struct {
	mu    sync.Mutex
	asked int
	next  func(n int) []netip.Addr
}

func (o *owner) lookup(context.Context, string) ([]netip.Addr, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked++
	return o.next(o.asked - 1), nil
}

// probed is a Names whose connections go nowhere, and the addresses they were let through to.
func probed(o *owner, closed func(ClosedName)) (*Names, *[]string) {
	n := NewNames(NamesOptions{Lookup: o.lookup, Closed: closed})
	var reached []string
	n.dial = func(_ context.Context, policy safefetch.Policy, address string) (net.Conn, error) {
		to := netip.MustParseAddrPort(address)
		if err := policy(to.Addr()); err != nil {
			return nil, err
		}
		reached = append(reached, to.Addr().String())
		return nil, errors.New("nobody listens")
	}
	return n, &reached
}

// Who owns a name of an installation cannot find the nodes by leading it to one address after
// another: an answer stands for NameHold, and once NameRefusalsMax of a day have hit something
// hidden, the name is closed without a look at DNS until the day ends.
func TestNamesEndTheSearchForNodes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		time.Sleep(time.Unix(Day(now)+daySeconds, 0).Sub(now)) // to the start of a day
		// 203.0.114.7, .10 and .11 are nodes of testDoc; every other address of the network answers.
		dns := &owner{next: func(n int) []netip.Addr { return addrs(fmt.Sprintf("203.0.114.%d", n%12)) }}
		var closed []ClosedName
		n, reached := probed(dns, func(c ClosedName) { closed = append(closed, c) })
		policy := AddrPolicy(mustPolicy(t, testDoc), testLocal(Options{}))
		probe := func(host, mask string) error {
			_, err := n.Dial(t.Context(), "crm", Verdict{Host: host, Mask: mask}, 443, policy)
			return err
		}
		for range 256 {
			if err := probe("x.evil.example", ""); errors.Is(err, ErrAddress) {
				t.Fatal(err)
			}
		}
		if dns.asked != 1 {
			t.Fatalf("%d questions at once", dns.asked)
		}
		hits := 0
		for range int((24*time.Hour)/NameHold) - 2 {
			time.Sleep(NameHold)
			if asked := dns.asked; errors.Is(probe("x.evil.example", ""), ErrAddress) && dns.asked > asked {
				hits++
			}
		}
		if want := (ClosedName{"crm", "x.evil.example"}); hits != NameRefusalsMax || !slices.Equal(closed, []ClosedName{want}) || dns.asked != 12 {
			t.Errorf("%d addresses were found by %d questions, closed %v", hits, dns.asked, closed)
		}
		if slices.Contains(*reached, "203.0.114.7") {
			t.Error("a node was dialled")
		}
		// The rest of the day a mask is closed by its first name that hits, and with it all others.
		dns.next = func(int) []netip.Addr { return addrs("203.0.114.7") }
		asked := dns.asked
		for i := range 20 {
			if err := probe(fmt.Sprintf("a%d.example.com", i), "*.example.com"); !errors.Is(err, ErrAddress) {
				t.Errorf("a name under the mask: %v", err)
			}
		}
		if dns.asked != asked+1 {
			t.Errorf("%d names of a mask were asked for", dns.asked-asked)
		}
		if _, err := n.Dial(t.Context(), "shop", Verdict{Host: "x.evil.example"}, 443, policy); !errors.Is(err, ErrAddress) || dns.asked != asked+2 {
			t.Errorf("another installation: %v", err)
		}
		time.Sleep(2 * NameHold) // midnight is over
		dns.next = func(int) []netip.Addr { return addrs("1.1.1.1") }
		if err := probe("x.evil.example", ""); errors.Is(err, ErrAddress) {
			t.Errorf("the next day: %v", err)
		}
	})
}

// What everybody knows to be closed tells nothing: a host that leads to a private address or to
// Telegram by mistake is refused, and works again with the next answer.
func TestNamesCountHiddenAddressesAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dns := &owner{next: func(n int) []netip.Addr { return addrs([]string{"10.0.0.1", "149.154.167.220"}[n%2]) }}
		n, _ := probed(dns, func(c ClosedName) { t.Errorf("%v is closed", c) })
		policy := AddrPolicy(mustPolicy(t, testDoc), testLocal(Options{}))
		for i := range 2 * NameRefusalsMax {
			if _, err := n.Dial(t.Context(), "crm", Verdict{Host: "api.acme.dev"}, 443, policy); !errors.Is(err, ErrAddress) || dns.asked != i+1 {
				t.Errorf("%v after %d questions", err, dns.asked)
			}
			time.Sleep(NameHold)
		}
	})
}

// Look-ups that run at the same time do not get an answer each: the first one stands for all.
func TestNamesKeepOneAnswerOfMany(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dns := &owner{next: func(n int) []netip.Addr { return addrs(fmt.Sprintf("203.0.115.%d", n)) }}
		n, reached := probed(dns, nil)
		n.o.Lookup = func(ctx context.Context, name string) ([]netip.Addr, error) {
			defer time.Sleep(time.Second)
			return dns.lookup(ctx, name)
		}
		var mu sync.Mutex
		dial := n.dial
		n.dial = func(ctx context.Context, policy safefetch.Policy, address string) (net.Conn, error) {
			mu.Lock()
			defer mu.Unlock()
			return dial(ctx, policy, address)
		}
		var all sync.WaitGroup
		for range ConnectsPerSecond {
			all.Go(func() {
				_, _ = n.Dial(t.Context(), "crm", Verdict{Host: "api.acme.dev"}, 443, func(netip.Addr) error { return nil })
			})
		}
		all.Wait()
		if got := slices.Compact(*reached); dns.asked != ConnectsPerSecond || len(got) != 1 {
			t.Errorf("%d questions at once led to %v", dns.asked, got)
		}
	})
}

// One connection tries NameAddrsMax addresses at most, of both families, and a mask cannot fill
// the memory with its names.
func TestNamesAreBounded(t *testing.T) {
	var many []netip.Addr
	for i := range 70 {
		many = append(many, netip.AddrFrom4([4]byte{203, 0, 115, byte(i)}), netip.MustParseAddr(fmt.Sprintf("::ffff:203.0.115.%d", i)))
	}
	many = append(many, addrs("2606:4700::1", "2606:4700::2")...)
	n, reached := probed(&owner{next: func(int) []netip.Addr { return many }}, nil)
	open := func(netip.Addr) error { return nil }
	_, _ = n.Dial(t.Context(), "crm", Verdict{Host: "api.acme.dev"}, 443, open)
	if want := []string{"203.0.115.0", "2606:4700::1", "203.0.115.1", "2606:4700::2", "203.0.115.2", "203.0.115.3", "203.0.115.4", "203.0.115.5"}; !slices.Equal(*reached, want) {
		t.Errorf("%v, want %v", *reached, want)
	}
	for i := range heldNames + 10 {
		_, _ = n.Dial(t.Context(), "crm", Verdict{Host: fmt.Sprintf("a%d.example.com", i), Mask: "*.example.com"}, 443, open)
	}
	if held := len(n.installs["crm"].held); held != heldNames {
		t.Errorf("%d answers are kept", held)
	}
}

// A closed address among others that are down closes the name, and one that takes the connection
// opens it: the rest is not looked at.
func TestNamesDial(t *testing.T) {
	_, port := listen(t, "127.0.0.1:0")
	loopback := netip.MustParseAddr("127.0.0.1")
	policy := func(a netip.Addr) error {
		if a == loopback {
			return nil
		}
		return closedBecause("the test says so")
	}
	for what, c := range map[string]struct {
		answer []netip.Addr
		port   string
		want   error
	}{
		"open behind closed": {addrs("10.0.0.1", "127.0.0.1"), port, nil},
		"closed, and down":   {addrs("127.0.0.1", "10.0.0.1"), "1", ErrAddress},
		"closed alone":       {addrs("10.0.0.1", "::1"), port, ErrAddress},
	} {
		n := NewNames(NamesOptions{Lookup: func(context.Context, string) ([]netip.Addr, error) { return c.answer, nil }})
		to, err := net.LookupPort("tcp", c.port)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := n.Dial(t.Context(), "crm", Verdict{Host: "api.acme.dev"}, to, policy)
		if err == nil {
			conn.Close()
		}
		if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
			t.Errorf("%s: %v", what, err)
		}
	}
	gone := NewNames(NamesOptions{Lookup: func(_ context.Context, name string) ([]netip.Addr, error) { return nil, nil }})
	if _, err := gone.Dial(t.Context(), "crm", Verdict{Host: "api.acme.dev"}, 443, policy); !isDNS(err) {
		t.Errorf("a name without addresses: %v", err)
	}
}

func isDNS(err error) bool {
	_, ok := errors.AsType[*net.DNSError](err)
	return ok
}
