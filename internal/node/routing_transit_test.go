package node

import (
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"

	"mikan/internal/nodeapi"
)

// The node takes the relay into a rule the panel marks Transit only when the rule names no
// inbound and no client and decides by the connection: such a rule is written as it is, any
// other keeps the relay out, whatever Transit says.
func TestTransitRuleLines(t *testing.T) {
	st := routingState(t)
	for _, tc := range []struct {
		name string
		rule nodeapi.RoutingRule
		want string
	}{
		{"by the destination", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}},
			"DOMAIN-SUFFIX,a.example,REJECT"},
		{"by any of the lists", nodeapi.RoutingRule{Transit: true, Domains: []string{"exact.example"}, IPCIDRs: []string{"203.0.113.0/24"}},
			"OR,((DOMAIN,exact.example),(IP-CIDR,203.0.113.0/24)),REJECT"},
		{"inverted", nodeapi.RoutingRule{Transit: true, Invert: true, DomainSuffixes: []string{"a.example"}},
			"NOT,((DOMAIN-SUFFIX,a.example)),REJECT"},
		{"by the ports alone", nodeapi.RoutingRule{Transit: true, DstPorts: []string{"443", "8000-9000"}},
			"DST-PORT,443/8000-9000,REJECT"},
		{"by the network alone", nodeapi.RoutingRule{Transit: true, Network: "udp"},
			"NETWORK,UDP,REJECT"},
		{"by every condition of the connection", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}, DstPorts: []string{"443"}, Network: "tcp"},
			"AND,((DOMAIN-SUFFIX,a.example),(DST-PORT,443),(NETWORK,TCP)),REJECT"},
		{"naming an inbound", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}, Inbounds: []string{"in-anytls"}},
			"AND,((NOT,((IN-NAME,mikan~relay))),(AND,((DOMAIN-SUFFIX,a.example),(IN-NAME,in-anytls)))),REJECT"},
		{"for a client", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}, Audience: true, Slots: []string{"s1"}},
			"AND,((NOT,((IN-NAME,mikan~relay))),(AND,((DOMAIN-SUFFIX,a.example),(IN-USER," + slot1UUID + "/s1)))),REJECT"},
		{"for a slot without the audience", nodeapi.RoutingRule{Transit: true, DstPorts: []string{"443"}, Slots: []string{"s1"}},
			"AND,((NOT,((IN-NAME,mikan~relay))),(AND,((DST-PORT,443),(IN-USER," + slot1UUID + "/s1)))),REJECT"},
		{"of no condition", nodeapi.RoutingRule{Transit: true},
			"NOT,((IN-NAME,mikan~relay)),REJECT"},
		{"not transit", nodeapi.RoutingRule{DomainSuffixes: []string{"a.example"}},
			"AND,((NOT,((IN-NAME,mikan~relay))),(DOMAIN-SUFFIX,a.example)),REJECT"},
		{"not transit, inverted", nodeapi.RoutingRule{Invert: true, DomainSuffixes: []string{"a.example"}},
			"AND,((NOT,((IN-NAME,mikan~relay))),(NOT,((DOMAIN-SUFFIX,a.example)))),REJECT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := st
			tc.rule.ID, tc.rule.Target = 1, nodeapi.RouteReject
			s.RoutingRules = []nodeapi.RoutingRule{tc.rule}
			rt := planRouting(s, routeEnv{})
			if len(rt.rules) != 1 || rt.rules[0] != tc.want {
				t.Fatalf("rules %q, want %q", rt.rules, tc.want)
			}
			raw, _, err := buildConfigCerts(s, testCert, nil, "", rt)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := executor.ParseWithBytes(raw); err != nil {
				t.Fatalf("the core refuses the config: %v", err)
			}
		})
	}
}

// A transit rule takes the relay's traffic after every REJECT rule of the node and before the
// relay's own way: one inverted for every other site opens the relay neither a private network
// nor port 25 nor a blocked site, and the site it leaves out goes the relay's way.
func TestTransitRulesComeAfterTheNodesRejects(t *testing.T) {
	st := routingState(t)
	st.RoutingRules = []nodeapi.RoutingRule{{ID: 1, Transit: true, Invert: true, DomainSuffixes: []string{"keep.example"}, Target: "EXT-1"}}
	raw, _, err := buildConfig(st, testCert, false, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		m    C.Metadata
		want string
	}{
		{"the loopback", C.Metadata{DstIP: mustAddr("127.0.0.1"), DstPort: 443}, "REJECT"},
		{"the metadata service", C.Metadata{DstIP: mustAddr("169.254.169.254"), DstPort: 80}, "REJECT"},
		{"port 25", C.Metadata{Host: "mail.example", DstPort: 25}, "REJECT"},
		{"a blocked site", C.Metadata{Host: "www.blocked.example", DstPort: 443}, "REJECT"},
		{"the rule's traffic", C.Metadata{Host: "else.example", DstPort: 443}, "EXT-1"},
		{"the rest goes the relay's way", C.Metadata{Host: "keep.example", DstPort: 443}, "NODE-3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.m
			m.NetWork, m.InName, m.InUser = C.TCP, nodeapi.RelayListener, "relay-2"
			if got := firstMatch(t, cfg.Rules, &m); got != tc.want {
				t.Fatalf("matched %s, want %s", got, tc.want)
			}
		})
	}
}

// The relay gets a UDP session per destination while a transit rule decides a UDP packet by
// its destination, and only then: a rule of TCP alone takes no UDP packet, or inverted, every
// one alike. Nothing of it pins the relay's destinations, or the names only the exit resolves
// would be refused.
func TestTransitUDPSessionsPerDestination(t *testing.T) {
	st := routingState(t)
	st.Filters = nil
	relay := &C.Metadata{InName: nodeapi.RelayListener, InUser: "relay-2"}
	for _, tc := range []struct {
		name string
		rule nodeapi.RoutingRule
		want bool
	}{
		{"a transit rule by the destination", nodeapi.RoutingRule{Transit: true, IPCIDRs: []string{"203.0.113.0/24"}}, true},
		{"by a port", nodeapi.RoutingRule{Transit: true, DstPorts: []string{"443"}}, true},
		{"inverted", nodeapi.RoutingRule{Transit: true, Invert: true, DomainSuffixes: []string{"a.example"}}, true},
		{"by the destination over UDP", nodeapi.RoutingRule{Transit: true, Network: "udp", DomainSuffixes: []string{"a.example"}}, true},
		{"by the destination over TCP alone", nodeapi.RoutingRule{Transit: true, Network: "tcp", DomainSuffixes: []string{"a.example"}}, false},
		{"inverted, over TCP alone", nodeapi.RoutingRule{Transit: true, Invert: true, Network: "tcp", DomainSuffixes: []string{"a.example"}}, false},
		{"by the network alone", nodeapi.RoutingRule{Transit: true, Network: "udp"}, false},
		{"not transit", nodeapi.RoutingRule{DomainSuffixes: []string{"a.example"}}, false},
		{"naming an inbound", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}, Inbounds: []string{"in-anytls"}}, false},
		{"for a client", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}, Audience: true, Slots: []string{"s1"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := st
			tc.rule.ID, tc.rule.Target = 1, "EXT-1"
			s.RoutingRules = []nodeapi.RoutingRule{tc.rule}
			udp := udpSubjects(s, planRouting(s, routeEnv{}))
			if got := udp.perDestination(relay); got != tc.want {
				t.Fatalf("the relay's UDP per destination: %v, want %v", got, tc.want)
			}
			if udp.has(relay) || scopedSubjects(s, "network") != nil {
				t.Fatal("the routing pins the relay's destinations")
			}
		})
	}
	// Through the node's tunnel: one socket of the relay, a session per destination.
	inner := &udpKeyRecorder{}
	tun := &Tunnel{inner: inner}
	st.RoutingRules = []nodeapi.RoutingRule{{ID: 1, Transit: true, DstPorts: []string{"443"}, Target: "EXT-1"}}
	tun.udpSubjects.Store(udpSubjects(st, planRouting(st, routeEnv{})))
	for _, host := range []string{"a.example", "a.example", "b.example"} {
		tun.HandleUDPPacket(udpSource{}, &C.Metadata{InName: nodeapi.RelayListener, InUser: "relay-2", Host: host, DstPort: 443})
	}
	if k := inner.keys; len(k) != 3 || k[0] != k[1] || k[1] == k[2] {
		t.Fatalf("the relay's UDP session keys = %q", k)
	}
}

// transitNode is a running node with a relay and the routing's rules given, on a test bench
// (private addresses open): the relay's traffic goes to listeners on the loopback.
func transitNode(t *testing.T, filters *nodeapi.Filters, rules ...nodeapi.RoutingRule) *Engine {
	t.Helper()
	e := startNode(t, true)
	relay := *cascadeState(t).Relay
	relay.Port = freePort(t)
	mustApply(t, e, nodeapi.DesiredState{Revision: 1, Relay: &relay, Filters: filters, RoutingRules: rules})
	return e
}

// relaySource is where the connections of another node's relay come from.
var relaySource = netip.MustParseAddrPort("198.51.100.20:40000")

// relayed is a connection of another node's relay to the loopback port as the relay's
// listener hands it to the node's tunnel, its REALITY done.
func relayed(network C.NetWork, port uint16) *C.Metadata {
	return &C.Metadata{NetWork: network, Type: C.VLESS, InName: nodeapi.RelayListener, InUser: "relay-2",
		SrcIP: relaySource.Addr(), SrcPort: relaySource.Port(), DstIP: loopback, DstPort: port}
}

// relayEchoes says whether what a connection of another node's relay sends to the loopback
// port comes back through the node.
func relayEchoes(t *testing.T, e *Engine, port uint16) bool {
	t.Helper()
	client, conn := net.Pipe()
	defer client.Close()
	// The deadline goes on before the handler starts: a refused connection closes the pipe,
	// and SetDeadline on a closed pipe fails.
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	go e.tun.HandleTCPConn(conn, relayed(C.TCP, port))
	if _, err := client.Write([]byte(through)); err != nil {
		return false
	}
	got := make([]byte, len(through))
	_, err := io.ReadFull(client, got)
	return err == nil && string(got) == through
}

// The node's core takes the relay's connections by the transit rules, after the node's REJECT
// rules and before the relay's own way, and by no rule of the node's own users.
func TestTransitRulesTakeTheRelay(t *testing.T) {
	open, taken, local, blocked := echoTCP(t), echoTCP(t), echoTCP(t), echoTCP(t)
	ports := func(p uint16) []string { return []string{strconv.Itoa(int(p))} }
	e := transitNode(t, &nodeapi.Filters{Egress: nodeapi.Egress{Ports: ports(blocked)}},
		nodeapi.RoutingRule{ID: 1, Transit: true, DstPorts: ports(taken), Target: nodeapi.RouteReject},
		nodeapi.RoutingRule{ID: 2, DstPorts: ports(local), Target: nodeapi.RouteReject},
		nodeapi.RoutingRule{ID: 3, Transit: true, DstPorts: ports(blocked), Target: nodeapi.RouteDirect},
	)
	for _, tc := range []struct {
		name string
		port uint16
		want bool
	}{
		{"the relay's own way", open, true},
		{"a transit rule", taken, false},
		{"a rule of the node's own users", local, true},
		{"an egress filter before a transit rule", blocked, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := relayEchoes(t, e, tc.port); got != tc.want {
				t.Fatalf("answered: %v, want %v", got, tc.want)
			}
		})
	}
}

// relaySocket is one UDP socket of another node's relay: its datagrams come into the node's
// tunnel as the relay's listener hands them over, and it counts the answers by the port they
// come from.
type relaySocket struct {
	mu      sync.Mutex
	answers map[int]int
}

// send sends a datagram of the socket to the loopback port through e.
func (s *relaySocket) send(e *Engine, port uint16) {
	e.tun.HandleUDPPacket(relayDatagram{s}, relayed(C.UDP, port))
}

func (s *relaySocket) answered(port uint16) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answers[int(port)]
}

// waitAnswers waits for the port to have answered n times, 5 s at most.
func (s *relaySocket) waitAnswers(t *testing.T, port uint16, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.answered(port) < n {
		if time.Now().After(deadline) {
			t.Fatalf("port %d answered %d times, want %d", port, s.answered(port), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// relayDatagram is a datagram of a relaySocket.
type relayDatagram struct{ socket *relaySocket }

func (relayDatagram) Data() []byte { return []byte(through) }
func (relayDatagram) Drop()        {}

func (relayDatagram) LocalAddr() net.Addr { return net.UDPAddrFromAddrPort(relaySource) }

func (d relayDatagram) WriteBack(b []byte, addr net.Addr) (int, error) {
	if from, ok := addr.(*net.UDPAddr); ok && string(b) == through {
		d.socket.mu.Lock()
		d.socket.answers[from.Port]++
		d.socket.mu.Unlock()
	}
	return len(b), nil
}

// One UDP socket of the relay, two destinations, two decisions: the socket went to the open
// port first, and the transit rule still refuses what it sends to the rule's port.
func TestTransitRulesDecideEachDestinationOfTheRelaysUDP(t *testing.T) {
	open, taken := echoUDP(t), echoUDP(t)
	e := transitNode(t, nil, nodeapi.RoutingRule{ID: 1, Transit: true, DstPorts: []string{strconv.Itoa(int(taken))}, Target: nodeapi.RouteReject})
	s := &relaySocket{answers: map[int]int{}}
	s.send(e, open)
	s.waitAnswers(t, open, 1)
	s.send(e, taken)
	s.send(e, open)
	s.waitAnswers(t, open, 2)
	// The refused port would have answered by now, had it shared the open port's session.
	time.Sleep(100 * time.Millisecond)
	if n := s.answered(taken); n != 0 {
		t.Fatalf("the transit rule's port answered %d times: its datagram went the way of the socket's first", n)
	}
}
