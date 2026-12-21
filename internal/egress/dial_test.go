package egress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/safefetch"
)

// dnsServer is an authoritative server of an attacker's zone: it answers with a TTL of 0, the
// next question with the next set of addresses.
type dnsServer struct {
	conn    net.PacketConn
	answers [][]netip.Addr
	asked   atomic.Int32 // questions for A
}

func startDNS(t *testing.T, answers ...[]netip.Addr) *dnsServer {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	s := &dnsServer{conn: conn, answers: answers}
	go s.serve()
	return s
}

func (s *dnsServer) serve() {
	buf := make([]byte, 1500)
	for {
		n, from, err := s.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		if raw := s.answer(buf[:n]); raw != nil {
			_, _ = s.conn.WriteTo(raw, from)
		}
	}
}

// answer writes the reply to a message of one question by hand: the header, the question as it
// came, and records that point to its name. Both questions of a lookup get one set of
// addresses, as the count goes on with those for A.
func (s *dnsServer) answer(m []byte) []byte {
	const header, typeA, typeAAAA = 12, 1, 28
	end := header + bytes.IndexByte(m[min(header, len(m)):], 0) + 5 // the name, its type and class
	if len(m) < header || end < header+5 || end > len(m) {
		return nil
	}
	i, qtype := int(s.asked.Load()), m[end-3]
	if qtype == typeA {
		i = int(s.asked.Add(1)) - 1
	}
	out := append([]byte{m[0], m[1], 0x84, 0, 0, 1, 0, 0, 0, 0, 0, 0}, m[header:end]...)
	for _, a := range s.answers[min(i, len(s.answers)-1)] {
		if a.Is4() && qtype == typeA || a.Is6() && qtype == typeAAAA {
			out = append(out, 0xc0, header, 0, qtype, 0, 1, 0, 0, 0, 0, 0, byte(a.BitLen()/8))
			out = append(out, a.AsSlice()...)
			out[7]++
		}
	}
	return out
}

func (s *dnsServer) resolver() *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", s.conn.LocalAddr().String())
	}}
}

func addrs(list ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(list))
	for _, s := range list {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

// listen counts the connections to a server at ip.
func listen(t *testing.T, address string) (*atomic.Int32, string) {
	t.Helper()
	l, err := net.Listen("tcp", address)
	if err != nil {
		t.Skipf("no second loopback address to listen on: %v", err)
	}
	t.Cleanup(func() { l.Close() })
	var n atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			c.Close()
		}
	}()
	_, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return &n, port
}

// A name that is allowed leads where its owner's DNS says, and the owner may say one thing to a
// check and another to the connection. The address is judged as it is dialled, so neither a new
// answer nor one closed address among others gets a connection.
func TestDialRebinding(t *testing.T) {
	const host = "rebind.example.com"
	policy := mustPolicy(t, testDoc)
	if _, code := policy.Allow("crm", host, 443); code != CodeOK {
		t.Fatal(code)
	}
	server, port := listen(t, "127.0.0.1:0")

	t.Run("a new answer", func(t *testing.T) {
		dns := startDNS(t, addrs("203.0.114.8"), addrs("127.0.0.1", "::1"))
		check := AddrPolicy(policy, testLocal(Options{}))
		first, err := dns.resolver().LookupNetIP(t.Context(), "ip4", host+".")
		if err != nil || len(first) != 1 || check(first[0]) != nil {
			t.Fatalf("the address to look at: %v %v", first, err)
		}
		dial(t, dns, check, host, port, false)
	})
	for _, list := range [][]netip.Addr{
		addrs("127.0.0.1"), addrs("127.0.0.1", "10.0.0.1", "169.254.169.254"), addrs("::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::1"),
		addrs("127.0.0.1", "::1", "198.41.0.4", "172.30.0.1", "203.0.114.7", "149.154.167.220"),
	} {
		t.Run(fmt.Sprint(list), func(t *testing.T) {
			dial(t, startDNS(t, list), AddrPolicy(policy, testLocal(Options{})), host, port, false)
		})
	}
	if n := server.Load(); n != 0 {
		t.Fatalf("the server on 127.0.0.1 got %d connections", n)
	}

	t.Run("one open among closed", func(t *testing.T) {
		open, _ := listen(t, net.JoinHostPort("127.0.0.2", port))
		check := AddrPolicy(policy, testLocal(Options{Allowed: func(a netip.Addr) bool { return a == netip.MustParseAddr("127.0.0.2") }}))
		dial(t, startDNS(t, addrs("127.0.0.1", "10.0.0.1", "127.0.0.2", "::1")), check, host, port, true)
		for deadline := time.Now().Add(5 * time.Second); open.Load() == 0 && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		if n, o := server.Load(), open.Load(); n != 0 || o != 1 {
			t.Errorf("%d connections to the closed address, %d to the open one", n, o)
		}
	})
}

// dial connects as the proxy does: by the name, through the dialer that asks the policy.
func dial(t *testing.T, dns *dnsServer, check safefetch.Policy, host, port string, open bool) {
	t.Helper()
	d := safefetch.Dialer(check, 5*time.Second)
	d.Resolver = dns.resolver()
	conn, err := d.DialContext(t.Context(), "tcp", net.JoinHostPort(host+".", port))
	if err == nil {
		conn.Close()
	}
	if open != (err == nil) || !open && !errors.Is(err, ErrAddress) {
		t.Errorf("%v, want open=%v", err, open)
	}
	if dns.asked.Load() == 0 {
		t.Error("nobody asked the server of the zone")
	}
}

// The order of the checks is what keeps a name off the list from DNS: Allow knows the answer by
// the name alone, and only what it lets through is looked up.
func TestNamesOffTheListAreNotLookedUp(t *testing.T) {
	policy := mustPolicy(t, testDoc)
	dns := startDNS(t, addrs("127.0.0.1"))
	request := func(host string) Code {
		v, code := policy.Allow("crm", host, 443)
		if code != CodeOK {
			return code
		}
		if _, err := dns.resolver().LookupNetIP(t.Context(), "ip4", v.Host+"."); err != nil {
			t.Fatal(err)
		}
		return code
	}
	for _, host := range []string{"stolen-data.evil.example", "n1.example.net.evil.example", "a.b.example.com", "10.0.0.1", "panel.example.net", "api.telegram.org"} {
		if code := request(host); !slices.Contains(Refusals, code) {
			t.Errorf("%s: %s", host, code)
		}
	}
	if n := dns.asked.Load(); n != 0 {
		t.Errorf("%d names went to DNS", n)
	}
	if code := request("b.example.com"); code != CodeOK || dns.asked.Load() != 1 {
		t.Errorf("%s, %d questions", code, dns.asked.Load())
	}
}
