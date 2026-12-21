package egress

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The server's addresses are read again once they are five seconds old, so one that has come
// since is closed; none that can be read closes every address.
func TestLocalReadsInterfacesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		added := netip.MustParseAddr("198.41.0.99")
		var reads int
		var fail error
		list := ifaces("198.41.0.4/24")
		l := testLocal(Options{Interfaces: func() ([]net.Addr, error) {
			reads++
			if fail != nil {
				return nil, fail
			}
			return list()
		}})
		if err := l.check(added); err != nil || reads != 1 {
			t.Fatalf("not there yet: %v, %d reads", err, reads)
		}
		list = ifaces("198.41.0.4/24", "198.41.0.99/24")
		time.Sleep(interfacesEvery - time.Millisecond)
		if err := l.check(added); err != nil || reads != 1 {
			t.Fatalf("read before its time: %v, %d reads", err, reads)
		}
		time.Sleep(time.Millisecond)
		if err := l.check(added); !errors.Is(err, ErrAddress) || reads != 2 {
			t.Fatalf("five seconds on: %v, %d reads", err, reads)
		}
		fail = errors.New("no descriptors")
		time.Sleep(interfacesEvery)
		if err := l.check(netip.MustParseAddr("1.1.1.1")); !errors.Is(err, ErrAddress) || !errors.Is(err, fail) {
			t.Fatalf("addresses that cannot be read: %v", err)
		}
		fail = nil
		if err := l.check(netip.MustParseAddr("1.1.1.1")); err != nil {
			t.Fatalf("read again: %v", err)
		}
	})
}

// The addons' bridge is closed by its subnet, whatever addresses that has: those of the default
// one are private and closed twice.
func TestLocalSubnet(t *testing.T) {
	policy := AddrPolicy(mustPolicy(t, testDoc), NewLocal(Options{Subnet: netip.MustParsePrefix("11.78.0.0/24"), Interfaces: ifaces("11.78.0.1/24")}))
	for addr, closed := range map[string]bool{"11.78.0.5": true, "::ffff:11.78.0.5": true, "64:ff9b::b4e:5": true, "11.78.1.5": false} {
		if err := policy(netip.MustParseAddr(addr)); (err != nil) != closed {
			t.Errorf("%s: %v, want closed=%v", addr, err, closed)
		}
	}
}

// Every form of an interface's address counts, and one of no form at all closes nothing else.
func TestLocalInterfaceForms(t *testing.T) {
	l := testLocal(Options{Interfaces: func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPAddr{IP: net.ParseIP("198.41.0.4")},
			&net.IPNet{IP: net.IPv4(198, 41, 0, 5).To4(), Mask: net.CIDRMask(32, 32)},
			&net.IPNet{IP: net.ParseIP("2002:c629:6::1"), Mask: net.CIDRMask(16, 128)}, // tun6to4 of 198.41.0.6
			&net.IPNet{}, &net.UnixAddr{Name: "x"},
		}, nil
	}})
	for addr, closed := range map[string]bool{"198.41.0.4": true, "198.41.0.5": true, "198.41.0.6": true, "198.41.0.7": false} {
		if err := l.check(netip.MustParseAddr(addr)); (err != nil) != closed {
			t.Errorf("%s: %v, want closed=%v", addr, err, closed)
		}
	}
}

// resolver answers the names of Local in a test and counts what it was asked.
type resolver struct {
	mu      sync.Mutex
	answers map[string][]netip.Addr
	asked   map[string]int
}

func (r *resolver) set(name string, addrs ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.answers == nil {
		r.answers = map[string][]netip.Addr{}
	}
	delete(r.answers, name)
	for _, a := range addrs {
		r.answers[name] = append(r.answers[name], netip.MustParseAddr(a))
	}
}

func (r *resolver) lookup(_ context.Context, name string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asked == nil {
		r.asked = map[string]int{}
	}
	r.asked[name]++
	if a := r.answers[name]; len(a) > 0 {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

// The addresses the panel's names lead to are closed, once a minute read anew; a name that does
// not resolve keeps its last answer, and one that is no longer the panel's lets go of it.
func TestLocalResolvesThePanelsNames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r resolver
		r.set("panel.example.net", "198.41.1.1", "2a01:4f8:9::1", "64:ff9b::c629:105") // the last by a DNS64
		r.set("old.example.net", "198.41.1.2")
		names := []string{"panel.example.net", "old.example.net", "sub.example.net"}
		var mu sync.Mutex
		l := testLocal(Options{Lookup: r.lookup, Log: slog.New(slog.DiscardHandler), Names: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return names
		}})
		policy := AddrPolicy(mustPolicy(t, testDoc), l)
		closed := func(want map[string]bool) {
			t.Helper()
			for addr, c := range want {
				if err := policy(netip.MustParseAddr(addr)); (err != nil) != c {
					t.Errorf("%s: %v, want closed=%v", addr, err, c)
				}
			}
		}
		closed(map[string]bool{"198.41.1.1": false})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		synctest.Wait()
		closed(map[string]bool{"198.41.1.1": true, "2a01:4f8:9::1": true, "198.41.1.2": true, "64:ff9b::c629:101": true, "198.41.1.5": true, "198.41.1.3": false})

		r.set("panel.example.net", "198.41.1.3")
		r.set("old.example.net")
		time.Sleep(namesEvery)
		synctest.Wait()
		closed(map[string]bool{"198.41.1.1": false, "198.41.1.3": true, "198.41.1.2": true})

		mu.Lock()
		names = []string{"panel.example.net"}
		mu.Unlock()
		time.Sleep(namesEvery)
		synctest.Wait()
		closed(map[string]bool{"198.41.1.3": true, "198.41.1.2": false})
		if n := r.asked["panel.example.net"]; n != 3 {
			t.Errorf("asked for the panel's name %d times in two minutes", n)
		}

		// A name a policy has just brought does not wait for the minute.
		r.set("new.example.net", "198.41.1.4")
		mu.Lock()
		names = []string{"panel.example.net", "new.example.net"}
		mu.Unlock()
		time.Sleep(newNamesEvery)
		synctest.Wait()
		closed(map[string]bool{"198.41.1.3": true, "198.41.1.4": true})
		cancel()
		<-done
	})
}
