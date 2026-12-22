package egress

import (
	"cmp"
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

// Who owns a name of an installation cannot find the nodes, the panel or this server by leading it
// to one address after another: the first answer that hits one is the last of its day, and the admin
// hears of it.
func TestNamesEndTheSearchForNodes(t *testing.T) {
	var panel resolver
	panel.set("panel.example.net", "203.0.115.9")
	for what, hidden := range map[string]string{"a node": "203.0.114.7", "this server": "203.0.117.8", "the panel's name": "203.0.115.9"} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				toMidnight()
				at := netip.MustParseAddr(hidden).As4()
				dns := &owner{next: func(n int) []netip.Addr {
					return []netip.Addr{netip.AddrFrom4([4]byte{at[0], at[1], at[2], byte(n)}), netip.MustParseAddr("203.0.116.1")}
				}}
				var told []ClosedName
				n, reached := probed(dns, func(c ClosedName) { told = append(told, c) })
				local := testLocal(Options{Interfaces: ifaces("203.0.117.8/24"), Lookup: panel.lookup})
				local.resolveNames(t.Context(), []string{"panel.example.net"})
				policy := AddrPolicy(mustPolicy(t, testDoc), local)
				const answers, dials = int(24*time.Hour/NameHold) - 2, 2 * NameRefusalsMax
				for range answers {
					for range dials { // to dial an answer again tells nothing new, and closes nothing
						_, _ = n.Dial(t.Context(), "crm", Verdict{Host: "x.evil.example"}, 443, policy)
					}
					time.Sleep(NameHold)
				}
				if want := (ClosedName{"crm", "x.evil.example"}); dns.asked != int(at[3])+1 || !slices.Equal(told, []ClosedName{want}) {
					t.Errorf("%d questions, the admin heard of %v", dns.asked, told)
				}
				open := 0
				for _, addr := range *reached {
					if addr == "203.0.116.1" {
						open++
					}
				}
				if slices.Contains(*reached, hidden) || open != answers*dials {
					t.Errorf("the hidden address was dialled, or the open one beside it %d times of %d", open, answers*dials)
				}
				time.Sleep(2 * NameHold) // midnight is over
				if _, _ = n.Dial(t.Context(), "crm", Verdict{Host: "x.evil.example"}, 443, policy); dns.asked != int(at[3])+2 {
					t.Error("the next day the name is not asked for again")
				}
			})
		})
	}
}

// Once NameRefusalsMax answers of an installation have hit something hidden, the names and masks
// they were for are closed for the day without a look at DNS; other installations' are not.
func TestNamesCloseForTheDay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		toMidnight()
		dns := &owner{next: func(int) []netip.Addr { return addrs("203.0.114.7", "203.0.116.1") }}
		var told []ClosedName
		n, reached := probed(dns, func(c ClosedName) { told = append(told, c) })
		policy := AddrPolicy(mustPolicy(t, testDoc), testLocal(Options{}))
		mask := func(i int) Verdict { return Verdict{Host: fmt.Sprintf("a%d.example.com", i), Mask: "*.example.com"} }
		for i := range NameRefusalsMax + 20 {
			if _, err := n.Dial(t.Context(), "crm", mask(i), 443, policy); !errors.Is(err, ErrAddress) {
				t.Errorf("a name under the mask: %v", err)
			}
		}
		if dns.asked != NameRefusalsMax || len(*reached) != NameRefusalsMax-1 || !slices.Equal(told, []ClosedName{{"crm", "*.example.com"}}) {
			t.Errorf("%d names of a mask were asked for, %v dialled, the admin heard of %v", dns.asked, *reached, told)
		}
		if _, err := n.Dial(t.Context(), "shop", mask(0), 443, policy); !errors.Is(err, ErrAddress) || dns.asked != NameRefusalsMax+1 {
			t.Errorf("another installation: %v", err)
		}
		time.Sleep(24 * time.Hour)
		dns.next = func(int) []netip.Addr { return addrs("1.1.1.1") }
		if _, err := n.Dial(t.Context(), "crm", mask(0), 443, policy); errors.Is(err, ErrAddress) {
			t.Errorf("the next day: %v", err)
		}
	})
}

// toMidnight sleeps to the start of a UTC day.
func toMidnight() {
	now := time.Now()
	time.Sleep(time.Unix(Day(now)+daySeconds, 0).Sub(now))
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

// A name is asked for once however many wait for it, and its answer counts even when they have all
// hung up by then: an answer of thousands of addresses costs the resolver of Go a tenth of a second
// of a core. A failure stands for a while as well.
func TestNamesAskOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dns := &owner{next: func(n int) []netip.Addr { return addrs(fmt.Sprintf("203.0.115.%d", n)) }}
		n, reached := probed(dns, nil)
		var fail error
		n.o.Lookup = func(ctx context.Context, name string) ([]netip.Addr, error) {
			time.Sleep(time.Second)
			got, _ := dns.lookup(ctx, name)
			return got, cmp.Or(ctx.Err(), fail)
		}
		dial := func(ctx context.Context, host string) error {
			_, err := n.Dial(ctx, "crm", Verdict{Host: host}, 443, func(netip.Addr) error { return nil })
			return err
		}
		ctx, hangUp := context.WithTimeout(t.Context(), 70*time.Millisecond)
		defer hangUp()
		var all sync.WaitGroup
		for range ConnectsPerSecond {
			all.Go(func() {
				if start := time.Now(); !isDNS(dial(ctx, "api.acme.dev")) || time.Since(start) != 70*time.Millisecond {
					t.Error("a client that hung up is waited for")
				}
			})
		}
		all.Wait()
		_ = dial(t.Context(), "api.acme.dev")
		if dns.asked != 1 || !slices.Equal(*reached, []string{"203.0.115.0"}) {
			t.Errorf("%d questions led to %v", dns.asked, *reached)
		}

		fail = &net.DNSError{Err: "server misbehaving", Name: "b.acme.dev"}
		for range 2 {
			if err := dial(t.Context(), "b.acme.dev"); !isDNS(err) || dns.asked != 2 {
				t.Errorf("a failure: %v after %d questions", err, dns.asked)
			}
		}
		fail = nil
		time.Sleep(failureHold)
		if err := dial(t.Context(), "b.acme.dev"); isDNS(err) || dns.asked != 3 {
			t.Errorf("after a failure: %v after %d questions", err, dns.asked)
		}
	})
}

// Questions nobody waits for any more are bounded as connections are: a mask has names without end.
func TestNamesBoundTheQuestions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dns := &owner{next: func(int) []netip.Addr { return addrs("203.0.115.1") }}
		n, _ := probed(dns, nil)
		n.o.Lookup = func(ctx context.Context, name string) ([]netip.Addr, error) {
			got, _ := dns.lookup(ctx, name)
			<-ctx.Done()
			return got, ctx.Err()
		}
		ctx, hangUp := context.WithCancel(t.Context())
		hangUp()
		for i := range 2 * InstallConns {
			_, err := n.Dial(ctx, "crm", Verdict{Host: fmt.Sprintf("a%d.example.com", i), Mask: "*.example.com"}, 443, func(netip.Addr) error { return nil })
			if !isDNS(err) {
				t.Errorf("%v", err)
			}
		}
		synctest.Wait()
		if dns.asked != InstallConns {
			t.Errorf("%d questions at once", dns.asked)
		}
		time.Sleep(DialTimeout)
		synctest.Wait()
		if asking := n.installs["crm"].asking; asking != 0 {
			t.Errorf("%d questions have no end", asking)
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
