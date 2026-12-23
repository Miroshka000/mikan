//go:build linux

package main

import (
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/test/addons-net/report"
)

func TestSharedKnowsTheAddressesThatAreEverybodys(t *testing.T) {
	own := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/8"), netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("172.30.0.2/24"), netip.MustParsePrefix("10.9.0.6/31"), netip.MustParsePrefix("10.9.0.1/32"),
		netip.MustParsePrefix("192.168.1.130/25"), netip.MustParsePrefix("fe80::1/64"),
	}
	for _, tc := range []struct {
		addr, via string
		shared    bool
	}{
		{"172.30.0.255", "172.30.0.2", true},
		{"192.168.1.255", "192.168.1.130", true},
		{"224.0.0.251", "172.30.0.2", true},
		{"255.255.255.255", "172.30.0.2", true},
		{"ff02::1%eth0", "", true},
		{"172.30.0.3", "", false},
		{"172.31.0.255", "", false},
		{"192.168.1.127", "", false},
		{"10.9.0.7", "", false}, // a /31 has no broadcast address
		{"10.9.0.1", "", false},
		{"fe80::ffff:ffff:ffff:ffff%eth0", "", false}, // nor has IPv6
	} {
		via, shared := sharedAddr(netip.MustParseAddr(tc.addr), own)
		if shared != tc.shared || (via.IsValid() || tc.via != "") && via.String() != tc.via {
			t.Errorf("%s: %v via %v, want %v via %q", tc.addr, shared, via, tc.shared, tc.via)
		}
	}
	if via, shared := sharedAddr(netip.MustParseAddr("224.0.0.251"), own[:2]); !shared || via.IsValid() {
		t.Errorf("with the loopback alone the group goes via %v (%v)", via, shared)
	}
	for addr, want := range map[string]bool{"172.30.0.2": true, "::ffff:172.30.0.2": true, "fe80::1%eth0": true, "172.30.0.3": false, "172.30.0.255": false} {
		if got := isOwn(netip.MustParseAddr(addr), own); got != want {
			t.Errorf("%s is own: %v", addr, got)
		}
	}
}

func TestTCP(t *testing.T) {
	open, closed := serve(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }), closedPort(t)
	got := one(t, "tcp", closed, open, "no-such-name.invalid:80").Reach
	if len(got) != 3 || got[0].Target != closed || got[1].Target != open {
		t.Fatalf("got %+v", got)
	}
	if got[0].Outcome != report.Refused || got[0].Errno != "ECONNREFUSED" {
		t.Errorf("a closed port: %+v", got[0])
	}
	if got[1].Outcome != report.Passed || !strings.HasPrefix(got[1].From, "127.0.0.1:") {
		t.Errorf("an open port: %+v", got[1])
	}
	if got[2].Outcome != report.Failed {
		t.Errorf("a name that does not resolve: %+v", got[2])
	}
}

// The limits of the stand are on connections open at the same time, so they must be.
func TestTCPKeepsItsConnectionsOpen(t *testing.T) {
	var open atomic.Int32
	addr := serve(t, func(c net.Conn) {
		open.Add(1)
		_, _ = io.Copy(io.Discard, c)
		open.Add(-1)
	})
	until := func(want int32) {
		t.Helper()
		for start := time.Now(); open.Load() != want; time.Sleep(time.Millisecond) {
			if time.Since(start) > patience {
				t.Fatalf("%d connections are open, want %d", open.Load(), want)
			}
		}
	}
	// The report comes while they are held: the test beside it goes by that.
	next, stop := started(t, report.Parse, "tcp", "-conns", "4", "-every", "1ms", "-hold", "1h", addr)
	got := next().Reach
	until(4)
	stop()
	until(0)
	from := map[string]bool{}
	for _, r := range got {
		if r.Outcome != report.Passed {
			t.Errorf("%+v", r)
		}
		from[r.From] = true
	}
	if len(got) != 4 || len(from) != 4 {
		t.Errorf("%d attempts from %d addresses", len(got), len(from))
	}
}

func TestWatchPrintsWhatChanges(t *testing.T) {
	addr := closedPort(t)
	next, _ := started(t, report.Parse, "tcp", "-for", "1h", "-every", "1ms", addr)
	wait := func(want report.Outcome) time.Time {
		t.Helper()
		rep := next()
		// The listener takes the connection it has not accepted along: that one is reset, the next refused.
		if want == report.Refused && len(rep.Reach) == 1 && rep.Reach[0].Errno == "ECONNRESET" {
			rep = next()
		}
		if len(rep.Reach) != 1 || rep.Reach[0].Target != addr || rep.Reach[0].Outcome != want {
			t.Fatalf("%+v, want %s", rep, want)
		}
		return rep.At
	}
	wait(report.Refused)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	opened := wait(report.Passed)
	time.Sleep(20 * time.Millisecond) // and not a line for the attempts in the meantime
	closing := time.Now()
	ln.Close()
	if closed := wait(report.Refused); closed.Before(closing) || closing.Before(opened) {
		t.Errorf("open from %v to %v, closed at %v", opened, closed, closing)
	}
}

func TestWatchEndsByItself(t *testing.T) {
	if got := probe(t, "tcp", "-for", "50ms", "-every", "1ms", closedPort(t)); len(got) > 1 {
		t.Errorf("%d lines for a port that was closed all the time", len(got))
	}
}

func TestUDP(t *testing.T) {
	deaf, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer deaf.Close()
	free, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := free.LocalAddr().String()
	free.Close()

	got := one(t, "udp", "-timeout", "1s", deaf.LocalAddr().String(), closed).Reach
	if got[0].Outcome != report.Silent {
		t.Errorf("a socket that says nothing: %+v", got[0])
	}
	if got[1].Outcome != report.Refused || got[1].Errno != "ECONNREFUSED" {
		t.Errorf("a closed port: %+v", got[1])
	}
	datagram := make([]byte, 100)
	if n, _, err := deaf.ReadFrom(datagram); err != nil || string(datagram[:n]) != got[0].Token {
		t.Errorf("the datagram is %q (%v), the token %q", datagram[:n], err, got[0].Token)
	}
}

// An IPv4 address in IPv6's clothes is the same one: a broadcast address among them is still
// nobody's, and an echo request goes by ICMP.
func TestAMappedAddressIsAnIPv4One(t *testing.T) {
	next := journalOf(t, "-udp", "127.0.0.1:0")
	to := strings.Replace(next().To, "127.0.0.1", "[::ffff:127.0.0.1]", 1)
	if got := one(t, "udp", to).Reach[0]; got.Outcome != report.Passed || got.Target != to {
		t.Errorf("%+v", got)
	}
	if got := one(t, "ping", "-timeout", "5s", "::ffff:127.0.0.1").Reach[0]; got.Outcome != report.Passed && got.Outcome != report.Denied {
		t.Errorf("%+v", got)
	}
}

func TestListenWritesDownWhatComes(t *testing.T) {
	next := journalOf(t, "-tcp", "127.0.0.1:0", "-udp", "127.0.0.1:0")
	tcp, udp := next(), next()
	if tcp.Event != report.EventListen || tcp.Proto != "tcp" || udp.Event != report.EventListen || udp.Proto != "udp" {
		t.Fatalf("it listens on %+v and %+v", tcp, udp)
	}

	sent := one(t, "udp", udp.To).Reach[0]
	if sent.Outcome != report.Passed || sent.Answer != udp.To {
		t.Errorf("the listener does not answer: %+v", sent)
	}
	if got := next(); got.Event != report.EventDatagram || got.From != sent.From || got.Token != sent.Token || got.In != int64(len(sent.Token)) {
		t.Errorf("sent %+v, arrived %+v", sent, got)
	}

	conn, err := net.Dial("tcp", tcp.To)
	if err != nil {
		t.Fatal(err)
	}
	if got := next(); got.Event != report.EventOpen || got.To != tcp.To || got.From != conn.LocalAddr().String() {
		t.Errorf("a connection: %+v", got)
	}
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	said := make([]byte, 5)
	if _, err := io.ReadFull(conn, said); err != nil || string(said) != "hello" {
		t.Errorf("said back: %q (%v)", said, err)
	}
	conn.Close()
	if got := next(); got.Event != report.EventClose || got.From != conn.LocalAddr().String() || got.In != 5 || got.Out != 5 {
		t.Errorf("its end: %+v", got)
	}
}

// A forged datagram from one listener's address to another must not set them talking.
func TestListenDoesNotAnswerAnAnswer(t *testing.T) {
	next := journalOf(t, "-udp", "127.0.0.1:0")
	conn, err := net.Dial("udp", next().To)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, said := range []string{"re:one", "two"} {
		if _, err := conn.Write([]byte(said)); err != nil {
			t.Fatal(err)
		}
		if got := next(); got.Token != said {
			t.Errorf("arrived %+v", got)
		}
	}
	_ = conn.SetDeadline(time.Now().Add(patience))
	answer := make([]byte, 100)
	if n, err := conn.Read(answer); err != nil || string(answer[:n]) != "re:two" {
		t.Errorf("the first answer is %q (%v)", answer[:n], err)
	}
}

// 0.0.0.0 is IPv4's: a socket for both families would not take its groups.
func TestListenOnEveryIPv4Address(t *testing.T) {
	next := journalOf(t, "-udp", "0.0.0.0:0", "-group", report.ListenGroup)
	if udp := next(); !strings.HasPrefix(udp.To, "0.0.0.0:") {
		t.Errorf("listens on %+v", udp)
	}
}

func TestAPortOfABridgeHasNoAddressToJoinWith(t *testing.T) {
	network := func(cidr string) net.Addr {
		ip, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		return &net.IPNet{IP: ip, Mask: n.Mask}
	}
	port, bridge := []net.Addr{network("fe80::1/64")}, []net.Addr{network("fe80::2/64"), network("172.30.0.1/24")}
	if anyOfFamily(nil, true) || anyOfFamily(port, true) || !anyOfFamily(port, false) || !anyOfFamily(bridge, true) || !anyOfFamily(bridge, false) {
		t.Error("the family of an interface's addresses")
	}
}

// The image starts the probe without a word, on a port of every address.
func TestListenByItself(t *testing.T) {
	next := journalOf(t)
	if tcp := next(); tcp.Proto != "tcp" || !strings.HasSuffix(tcp.To, report.ListenAddr) {
		t.Errorf("listens on %+v", tcp)
	}
	if udp := next(); udp.Proto != "udp" || udp.To != "0.0.0.0"+report.ListenAddr {
		t.Errorf("listens on %+v", udp)
	}
}

// Whether a process may ping is the machine's to say, and the check must tell a no from its own
// fault.
func TestPing(t *testing.T) {
	got := one(t, "ping", "-timeout", "5s", "127.0.0.1").Reach[0]
	if got.Outcome != report.Passed && got.Outcome != report.Denied {
		t.Errorf("%+v", got)
	}
	if got.Outcome == report.Passed && got.Answer != "127.0.0.1" {
		t.Errorf("answered by %q", got.Answer)
	}
}
