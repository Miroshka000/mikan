package node

import (
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel/statistic"

	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/proto"
)

const relayKey = "SN3ZEwGwUfpBNbJ6EXWCIqaUD0g8F3iKTi8NJnHaX0s"

func cascadeState(t *testing.T) nodeapi.DesiredState {
	t.Helper()
	st := warpState()
	relay := proto.Template{"type": "vless", "reality-config": map[string]any{"dest": "www.microsoft.com:443", "private-key": relayKey,
		"short-id": []any{"a1b2c3d4"}, "server-names": []any{"www.microsoft.com"}}}
	st.Relay = &nodeapi.Relay{Port: "7443", Config: relay.JSON(), Users: []nodeapi.Slot{{Name: "relay-2", UUID: "0b4ddc4c-7c4f-4a36-9d62-6f1a44b8c4e1"}}}
	exit, _ := json.Marshal(map[string]any{"name": "ignored", "type": "vless", "server": "198.51.100.30", "port": 7443,
		"uuid": "1c5eed5d-8d5a-4b47-8e73-7a2b55c9d5f2", "tls": true, "servername": "www.microsoft.com", "network": "tcp", "udp": true,
		"client-fingerprint": "chrome", "reality-opts": map[string]any{"public-key": "kBPI_JRK3J0k3ShNb_g_6R1H4G4sdvIdC6V4hxGjyAw", "short-id": "a1b2c3d4"}})
	// The relay's own traffic leaves through node 3; in-anytls through node 3 too, which
	// wins over its WARP entry (exits come first).
	st.Exits = []nodeapi.Exit{{Name: nodeapi.ExitName(3), Proxy: exit, Inbounds: []string{nodeapi.RelayListener, "in-anytls", "in-gone"}}}
	return st
}

// A cascade: the relay listener and the exits parse with mihomo, exit rules come after
// the REJECT ones and before WARP's, and only listeners that exist are named.
func TestCascadeConfig(t *testing.T) {
	st := cascadeState(t)
	raw, _, err := buildConfig(st, proto.Cert{CertPath: "/tmp/c.pem", KeyPath: "/tmp/k.pem"}, false, "")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Proxies   []map[string]any `json:"proxies"`
		Rules     []string         `json:"rules"`
		Listeners []map[string]any `json:"listeners"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(cfg.Rules, "\n")
	want := "DST-PORT,25,REJECT\nIN-NAME,mikan~relay,NODE-3\nIN-NAME,in-anytls,NODE-3\nDOMAIN-SUFFIX,openai.com,WARP"
	if !strings.Contains(got, want) || strings.Contains(got, "in-gone") || strings.Contains(got, "IN-NAME,in-anytls,WARP") {
		t.Fatalf("rules:\n%s", got)
	}
	var relay map[string]any
	for _, l := range cfg.Listeners {
		if l["name"] == nodeapi.RelayListener {
			relay = l
		}
	}
	users, _ := relay["users"].([]any)
	if relay == nil || relay["port"] != "7443" || len(users) != 1 {
		t.Fatalf("relay listener: %v", relay)
	}
	names := []string{}
	for _, p := range cfg.Proxies {
		names = append(names, p["name"].(string))
	}
	if strings.Join(names, ",") != "WARP,NODE-3" {
		t.Fatalf("proxies: %v", names)
	}
	parsed, err := executor.ParseWithBytes(raw)
	if err != nil {
		t.Fatalf("mihomo refuses the config: %v", err)
	}
	if _, ok := parsed.Proxies["NODE-3"]; !ok {
		t.Fatal("NODE-3 not parsed")
	}
	if _, ok := parsed.Listeners[nodeapi.RelayListener]; !ok {
		t.Fatal("relay listener not parsed")
	}

	// Only VLESS relays and NODE-<id> names.
	bad := cascadeState(t)
	bad.Exits[0].Proxy = json.RawMessage(`{"type":"socks5","server":"1.2.3.4","port":1}`)
	if _, _, err := buildConfig(bad, proto.Cert{}, false, ""); err == nil {
		t.Fatal("a non-VLESS exit was accepted")
	}
	bad = cascadeState(t)
	bad.Exits[0].Name = "DIRECT"
	if _, _, err := buildConfig(bad, proto.Cert{}, false, ""); err == nil {
		t.Fatal("an exit named like a built-in policy was accepted")
	}
	if outboundKey(cascadeState(t), routing{}) == outboundKey(warpState(), routing{}) {
		t.Fatal("outboundKey must follow the exits")
	}
}

func TestScopedNetworkKeepsCheckedDestination(t *testing.T) {
	st := cascadeState(t)
	st.Slots = []nodeapi.Slot{{Name: "s1", UUID: "a83de115-cfed-416d-9f72-b0b6463a7c0f"}, {Name: "s2", UUID: "49fdcd9f-61ed-49b4-b347-69e0ea4140a2"}}
	st.Filters = &nodeapi.Filters{Egress: nodeapi.Egress{
		Domains: []string{"deny.example"},
		Scoped:  []nodeapi.ScopedEgress{{Kind: "network", Value: "203.0.113.0/24", Scope: "only", Slots: []string{"s1"}}},
	}}
	raw, _, err := buildConfig(st, proto.Cert{}, true, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	match := func(t *testing.T, m *C.Metadata, resolved netip.Addr) string {
		t.Helper()
		for _, r := range cfg.Rules {
			if ok, target := r.Match(m, C.RuleMatchHelper{ResolveIP: func() {
				if !m.Resolved() {
					m.DstIP = resolved
				}
			}}); ok {
				return target
			}
		}
		t.Fatal("no route matched")
		return ""
	}
	addr := netip.MustParseAddrPort("198.51.100.7:443")
	installDestinationChecks(cfg.Rules, nil)
	unfiltered := &C.Metadata{NetWork: C.TCP, InName: "in-anytls", Host: "safe.example", DstPort: 443}
	if target := match(t, unfiltered, addr.Addr()); target != "NODE-3" || unfiltered.Host != "safe.example" {
		t.Fatalf("ordinary relay route matched %s with metadata %+v", target, unfiltered)
	}
	installDestinationChecks(cfg.Rules, scopedSubjects(st, "network"))
	for _, network := range []C.NetWork{C.TCP, C.UDP} {
		t.Run(network.String(), func(t *testing.T) {
			// A client no rule names keeps the exit's DNS, a name the entry cannot resolve too.
			for _, route := range []struct{ host, target string }{{"only-at-exit.example", "NODE-3"}, {"openai.com", "WARP"}} {
				other := &C.Metadata{NetWork: network, InName: "in-anytls", InUser: "s2", Host: route.host, DstPort: 443}
				if route.target == "WARP" {
					other.InName = ""
				}
				if target := match(t, other, netip.Addr{}); target != route.target || other.Host != route.host {
					t.Fatalf("a client outside the rule: wanted %s, matched %s with metadata %+v", route.target, target, other)
				}
			}
			entry := &C.Metadata{NetWork: network, InName: "in-anytls", InUser: "s1", Host: "safe.example", DstPort: 443}
			if target := match(t, entry.Clone(), mustAddr("203.0.113.7")); target != "REJECT" {
				t.Fatalf("scoped network matched %s", target)
			}
			if target := match(t, entry.Clone(), netip.Addr{}); target != "REJECT" {
				t.Fatalf("unresolved destination matched %s", target)
			}
			if target := match(t, entry, addr.Addr()); target != "NODE-3" || entry.Host != "" || entry.RuleHost() != "safe.example" || entry.AddrPort() != addr {
				t.Fatalf("entry matched %s with metadata %+v", target, entry)
			}
			// The relay has already sniffed the name and Citrus cleared DstIP.
			relay := &C.Metadata{NetWork: network, InName: nodeapi.RelayListener, Host: "safe.example", SniffHost: "safe.example", DstPort: 443}
			if network == C.TCP {
				relay.RawDstAddr = net.TCPAddrFromAddrPort(addr)
			} else {
				relay.RawDstAddr = net.UDPAddrFromAddrPort(addr)
			}
			if target := match(t, relay, mustAddr("203.0.113.7")); target != "NODE-3" || relay.Host != "" || relay.RuleHost() != "safe.example" || relay.AddrPort() != addr {
				t.Fatalf("relay matched %s with metadata %+v", target, relay)
			}
			relay.SniffHost = "deny.example"
			if target := match(t, relay, netip.Addr{}); target != "REJECT" {
				t.Fatalf("global domain block matched %s", target)
			}
			for _, route := range []struct{ host, target string }{{"openai.com", "WARP"}, {"direct.example", "DIRECT"}} {
				m := &C.Metadata{NetWork: network, InUser: "s1", Host: route.host, DstPort: 443}
				if target := match(t, m, addr.Addr()); target != route.target || m.Host != "" || m.RuleHost() != route.host || m.AddrPort() != addr {
					t.Fatalf("wanted %s, matched %s with metadata %+v", route.target, target, m)
				}
			}
		})
	}
}

type udpKeyRecorder struct {
	C.Tunnel
	keys []string
}

func (r *udpKeyRecorder) HandleUDPPacket(p C.UDPPacket, m *C.Metadata) {
	r.keys = append(r.keys, C.NatKey(p, m))
}

type udpSource struct{ C.UDPPacket }

func (udpSource) LocalAddr() net.Addr {
	return net.UDPAddrFromAddrPort(netip.MustParseAddrPort("192.0.2.5:1001"))
}

// A config without rules has nothing to pin, even with a scoped network rule in the state.
func TestDestinationChecksWithoutRules(t *testing.T) {
	pin := &subjects{named: map[string]bool{"s1": true}}
	for _, rules := range [][]C.Rule{nil, {}} {
		installDestinationChecks(rules, pin)
	}
}

// A UDP session per destination for the clients scoped rules decide for, and one per
// socket (full-cone NAT) for everyone else.
func TestScopedUDPSessionsPerDestination(t *testing.T) {
	inner := &udpKeyRecorder{}
	tun := &Tunnel{inner: inner}
	keys := func(m *C.Metadata, destinations ...string) []string {
		t.Helper()
		inner.keys = nil
		for _, host := range destinations {
			m.Host = host
			if m.InName == nodeapi.RelayListener {
				tun.HandleUDPPacket(udpSource{}, m)
			} else {
				tun.forwardUDP(udpSource{}, m)
			}
		}
		return inner.keys
	}
	shared := func(k []string) bool { return k[0] == k[len(k)-1] }
	client := func(user string) *C.Metadata { return &C.Metadata{InName: "in-anytls", InUser: user, DstPort: 443} }
	relay := &C.Metadata{InName: nodeapi.RelayListener, InUser: "relay-2", DstPort: 443}

	if !shared(keys(client("s1"), "a.example", "b.example")) {
		t.Fatal("without scoped filters, destinations on one UDP socket share a session")
	}
	st := nodeapi.DesiredState{
		Slots: []nodeapi.Slot{{Name: "s1", UUID: "a83de115-cfed-416d-9f72-b0b6463a7c0f"}, {Name: "s2", UUID: "49fdcd9f-61ed-49b4-b347-69e0ea4140a2"}},
		Filters: &nodeapi.Filters{Egress: nodeapi.Egress{Scoped: []nodeapi.ScopedEgress{
			{Kind: "domain", Value: "blocked.example", Scope: "only", Slots: []string{"s1"}},
		}}},
	}
	tun.udpSubjects.Store(scopedSubjects(st))
	if k := keys(client("s1"), "a.example", "a.example", "b.example"); k[0] != k[1] || k[1] == k[2] {
		t.Fatalf("the rule's client: UDP session keys = %q", k)
	}
	if !shared(keys(client("s2"), "a.example", "b.example")) || !shared(keys(relay, "a.example", "b.example")) {
		t.Fatal("a client outside the rule and the relay keep one session per socket")
	}
	// An except rule decides for everyone it does not exempt, shared-key clients too.
	st.Filters.Egress.Scoped[0].Scope = "except"
	tun.udpSubjects.Store(scopedSubjects(st))
	for user, perDestination := range map[string]bool{"s1": false, "s2": true, "": true} {
		if shared(keys(client(user), "a.example", "b.example")) == perDestination {
			t.Fatalf("except rule, client %q: per destination wanted %v", user, perDestination)
		}
	}
	// A personal exception blocks nothing and changes no session.
	st.Filters.Egress.Scoped[0].Scope = "allow"
	if scopedSubjects(st) != nil {
		t.Fatal("an allow rule made UDP sessions per destination")
	}
}

// recordingTunnel stands for mihomo's tunnel: it notes what reached it.
type recordingTunnel struct{ tcp atomic.Int32 }

func (r *recordingTunnel) HandleTCPConn(conn net.Conn, _ *C.Metadata) { r.tcp.Add(1); _ = conn.Close() }
func (r *recordingTunnel) HandleUDPPacket(C.UDPPacket, *C.Metadata)   {}
func (r *recordingTunnel) NatTable() C.NatTable                       { return nil }

// The relay's connections reach mihomo without a subscriber; any other unknown user is
// turned away.
func TestRelayBypassesAccounting(t *testing.T) {
	inner := &recordingTunnel{}
	tun := &Tunnel{inner: inner, reg: NewRegistry("e", 0, time.Minute, time.Now, &fakeCore{})}
	a, b := net.Pipe()
	defer b.Close()
	tun.HandleTCPConn(a, &C.Metadata{Type: C.VLESS, InName: nodeapi.RelayListener, InUser: "relay-2", SrcIP: mustAddr("198.51.100.20")})
	c, d := net.Pipe()
	defer d.Close()
	tun.HandleTCPConn(c, &C.Metadata{Type: C.VLESS, InName: "in-vless", InUser: "relay-2", SrcIP: mustAddr("198.51.100.20")})
	if inner.tcp.Load() != 1 {
		t.Fatalf("connections that reached mihomo: %d, want only the relay's", inner.tcp.Load())
	}
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }

type fakeTracker struct {
	C.Connection
	id      string
	info    *statistic.TrackerInfo
	manager *statistic.Manager
	closed  atomic.Bool
	onClose func()
}

func (f *fakeTracker) ID() string                   { return f.id }
func (f *fakeTracker) Info() *statistic.TrackerInfo { return f.info }
func (f *fakeTracker) Close() error {
	if f.closed.CompareAndSwap(false, true) {
		f.manager.Leave(f)
		if f.onClose != nil {
			f.onClose()
		}
	}
	return nil
}

var fakeTrackerSeq atomic.Int64

func joinFakeTracker(t *testing.T, network C.NetWork, inName, inUser string, chain C.Chain, onClose func()) *fakeTracker {
	t.Helper()
	tr := &fakeTracker{
		id:      "fake-" + strconv.FormatInt(fakeTrackerSeq.Add(1), 10),
		manager: statistic.DefaultManager,
		info: &statistic.TrackerInfo{
			Metadata: &C.Metadata{NetWork: network, InName: inName, InUser: inUser},
			Chain:    chain,
		},
		onClose: onClose,
	}
	statistic.DefaultManager.Join(tr)
	t.Cleanup(func() { statistic.DefaultManager.Leave(tr) })
	return tr
}

func testExitProxy(server string, port int, uuid string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"name": "ignored", "type": "vless", "server": server, "port": port,
		"uuid": uuid, "tls": true, "servername": "www.microsoft.com", "network": "tcp", "udp": true,
		"client-fingerprint": "chrome",
		"reality-opts":       map[string]any{"public-key": "kBPI_JRK3J0k3ShNb_g_6R1H4G4sdvIdC6V4hxGjyAw", "short-id": "a1b2c3d4"},
	})
	return raw
}

func startCascadeEngine(t *testing.T) (*Engine, *nodeapi.TLSFiles) {
	t.Helper()
	e, err := Start(Options{DataDir: t.TempDir(), Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.Apply(nodeapi.DesiredState{Revision: 999}) })
	pair, err := nodetls.Generate("node.test", x509.ExtKeyUsageServerAuth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return e, &nodeapi.TLSFiles{CertPEM: pair.CertPEM, KeyPEM: pair.KeyPEM}
}

func TestDiffCascadeClose(t *testing.T) {
	exit3 := testExitProxy("198.51.100.30", 7443, "1c5eed5d-8d5a-4b47-8e73-7a2b55c9d5f2")
	exit4 := testExitProxy("198.51.100.40", 7443, "2d6ffe6e-9e6b-4c58-9f84-8b3c66da0603")
	base := nodeapi.DesiredState{
		Inbounds: []nodeapi.Inbound{{Name: "in-a"}, {Name: "in-b"}},
		Exits: []nodeapi.Exit{
			{Name: nodeapi.ExitName(3), Proxy: exit3, Inbounds: []string{"in-a", "in-gone"}},
			{Name: nodeapi.ExitName(4), Proxy: exit4, Inbounds: []string{"in-a", "in-b"}},
		},
		Relay: &nodeapi.Relay{Users: []nodeapi.Slot{
			{Name: "relay-2", UUID: "u2"},
			{Name: "relay-5", UUID: "u5"},
			{Name: "relay-7", UUID: "u7"},
			{Name: "", UUID: "ignored"},
		}},
	}
	if f := diffCascadeClose(base, base); len(f.changedExits) != 0 || f.closeAllRelay || len(f.removedRelayUsers) != 0 || len(f.rekeyedRelayUsers) != 0 || len(f.victims) != 0 {
		t.Fatalf("identical state produced non-empty close filter: %+v", f)
	}
	// Duplicate inbound goes to the first exit (NODE-3); dropping NODE-3 moves in-a to NODE-4.
	// Removing relay-7 goes to removedRelayUsers; re-keying relay-5 goes to rekeyedRelayUsers,
	// while empty user names are ignored.
	next := base
	next.Exits = []nodeapi.Exit{{Name: nodeapi.ExitName(4), Proxy: exit4, Inbounds: []string{"in-a", "in-b"}}}
	next.Relay = &nodeapi.Relay{Users: []nodeapi.Slot{{Name: "relay-2", UUID: "u2"}, {Name: "relay-5", UUID: "u5-new"}}}
	f := diffCascadeClose(base, next)
	if f.changedExits["in-a"] != "NODE-3" || len(f.changedExits) != 1 {
		t.Fatalf("changedExits = %+v, want only in-a -> NODE-3", f.changedExits)
	}
	if f.closeAllRelay || !f.removedRelayUsers["relay-7"] || f.removedRelayUsers["relay-5"] || f.removedRelayUsers["relay-2"] || f.removedRelayUsers[""] {
		t.Fatalf("removedRelayUsers = %+v", f.removedRelayUsers)
	}
	if !f.rekeyedRelayUsers["relay-5"] || f.rekeyedRelayUsers["relay-2"] || f.rekeyedRelayUsers["relay-7"] {
		t.Fatalf("rekeyedRelayUsers = %+v", f.rekeyedRelayUsers)
	}

	// Capture re-keyed relay trackers before replacement credentials are published, then
	// collect the remaining matches under e.mu before unlock: both a replacement-key
	// connection joining after captureRekeyed and a later Apply's connection joining after
	// collect must stay alive when close runs after unlock.
	oldKey := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-5", C.Chain{"DIRECT"}, nil)
	removed := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-7", C.Chain{"DIRECT"}, nil)
	oldExit := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"NODE-3"}, nil)
	f.captureRekeyed()
	newKey := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-5", C.Chain{"DIRECT"}, nil)
	f.collect()
	laterApplyExit := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"NODE-3"}, nil)
	f.close()

	if !oldKey.closed.Load() {
		t.Fatal("pre-existing tracker for re-keyed relay user must be closed")
	}
	if !removed.closed.Load() {
		t.Fatal("tracker for removed relay user must be closed")
	}
	if !oldExit.closed.Load() {
		t.Fatal("pre-existing tracker for changed exit must be closed")
	}
	if newKey.closed.Load() {
		t.Fatal("replacement-key tracker joining after capture must stay alive")
	}
	if laterApplyExit.closed.Load() {
		t.Fatal("tracker joining after collect (e.g. from a later Apply) must stay alive")
	}
}

func TestCascadeCloseOnRemove(t *testing.T) {
	for _, tc := range []struct {
		name string
		warp bool
	}{
		{name: "to_direct", warp: false},
		{name: "to_warp", warp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, tlsFiles := startCascadeEngine(t)
			ws := []byte(`{"type":"vless","ws-path":"/w","mikan":{"tls":"node"}}`)
			inA := nodeapi.Inbound{Name: "in-a", Port: freePort(t), Config: ws}
			inB := nodeapi.Inbound{Name: "in-b", Port: freePort(t), Config: ws}
			inC := nodeapi.Inbound{Name: "in-c", Port: freePort(t), Config: ws}
			exit3 := testExitProxy("198.51.100.30", 7443, "1c5eed5d-8d5a-4b47-8e73-7a2b55c9d5f2")
			slot := nodeapi.Slot{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "a"}

			initial := nodeapi.DesiredState{
				Revision: 1,
				Inbounds: []nodeapi.Inbound{inA, inB, inC},
				Slots:    []nodeapi.Slot{slot},
				TLS:      tlsFiles,
				Exits:    []nodeapi.Exit{{Name: nodeapi.ExitName(3), Proxy: exit3, Inbounds: []string{"in-a", "in-b"}}},
			}
			if _, err := e.Apply(initial); err != nil {
				t.Fatal(err)
			}

			var unlockedDuringClose atomic.Bool
			var revDuringClose atomic.Int64
			aTCP := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"NODE-3"}, func() {
				if e.mu.TryLock() {
					unlockedDuringClose.Store(true)
					e.mu.Unlock()
				}
				revDuringClose.Store(e.Health().Revision)
			})
			aUDP := joinFakeTracker(t, C.UDP, "in-a", "s1", C.Chain{"NODE-3"}, nil)
			aDirect := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"DIRECT"}, nil)
			aWarp := joinFakeTracker(t, C.UDP, "in-a", "s1", C.Chain{warpProxy}, nil)
			aManualExt := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"EXT-1", "GRP-1"}, nil)
			bNode3 := joinFakeTracker(t, C.TCP, "in-b", "s1", C.Chain{"NODE-3"}, nil)
			cDirect := joinFakeTracker(t, C.TCP, "in-c", "s1", C.Chain{"DIRECT"}, nil)

			next := initial
			next.Revision = 2
			next.Exits = []nodeapi.Exit{{Name: nodeapi.ExitName(3), Proxy: exit3, Inbounds: []string{"in-b"}}}
			if tc.warp {
				w := *warpState().Warp
				w.Inbounds = []string{"in-a"}
				next.Warp = &w
			}
			if _, err := e.Apply(next); err != nil {
				t.Fatal(err)
			}

			if !aTCP.closed.Load() || !aUDP.closed.Load() {
				t.Fatalf("expected old cascade trackers on in-a to be closed: tcp=%v udp=%v", aTCP.closed.Load(), aUDP.closed.Load())
			}
			if !unlockedDuringClose.Load() {
				t.Fatal("tracker Close ran while e.mu was still locked")
			}
			if revDuringClose.Load() != 2 {
				t.Fatalf("expected new state revision 2 to be applied before closing trackers, got %d", revDuringClose.Load())
			}
			for name, tr := range map[string]*fakeTracker{
				"in-a DIRECT":         aDirect,
				"in-a WARP":           aWarp,
				"in-a manual EXT/GRP": aManualExt,
				"in-b NODE-3":         bNode3,
				"in-c DIRECT":         cDirect,
			} {
				if tr.closed.Load() {
					t.Errorf("unrelated tracker %s must stay alive", name)
				}
			}
		})
	}
}

func TestCascadeCloseOnExitChange(t *testing.T) {
	e, tlsFiles := startCascadeEngine(t)
	ws := []byte(`{"type":"vless","ws-path":"/w","mikan":{"tls":"node"}}`)
	inA := nodeapi.Inbound{Name: "in-a", Port: freePort(t), Config: ws}
	inB := nodeapi.Inbound{Name: "in-b", Port: freePort(t), Config: ws}
	relayTpl := proto.Template{"type": "vless", "reality-config": map[string]any{
		"dest": "www.microsoft.com:443", "private-key": relayKey,
		"short-id": []any{"a1b2c3d4"}, "server-names": []any{"www.microsoft.com"},
	}}
	relay := &nodeapi.Relay{
		Port:   freePort(t),
		Config: relayTpl.JSON(),
		Users:  []nodeapi.Slot{{Name: "relay-1", UUID: "0b4ddc4c-7c4f-4a36-9d62-6f1a44b8c4e1"}},
	}
	exit3 := testExitProxy("198.51.100.30", 7443, "1c5eed5d-8d5a-4b47-8e73-7a2b55c9d5f2")
	exit4 := testExitProxy("198.51.100.40", 7443, "2d6ffe6e-9e6b-4c58-9f84-8b3c66da0603")
	slot := nodeapi.Slot{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "a"}

	initial := nodeapi.DesiredState{
		Revision: 1,
		Inbounds: []nodeapi.Inbound{inA, inB},
		Slots:    []nodeapi.Slot{slot},
		TLS:      tlsFiles,
		Relay:    relay,
		Exits: []nodeapi.Exit{
			{Name: nodeapi.ExitName(3), Proxy: exit3, Inbounds: []string{"in-a", "in-b", nodeapi.RelayListener}},
			{Name: nodeapi.ExitName(4), Proxy: exit4},
		},
	}
	if _, err := e.Apply(initial); err != nil {
		t.Fatal(err)
	}

	aOldTCP := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"NODE-3"}, nil)
	aOldUDP := joinFakeTracker(t, C.UDP, "in-a", "s1", C.Chain{"NODE-3"}, nil)
	aNew := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"NODE-4"}, nil)
	aManual := joinFakeTracker(t, C.TCP, "in-a", "s1", C.Chain{"DIRECT"}, nil)
	bOld := joinFakeTracker(t, C.TCP, "in-b", "s1", C.Chain{"NODE-3"}, nil)
	relayOld := joinFakeTracker(t, C.UDP, nodeapi.RelayListener, "relay-1", C.Chain{"NODE-3"}, nil)
	relayNew := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-1", C.Chain{"NODE-4"}, nil)

	next := initial
	next.Revision = 2
	next.Exits = []nodeapi.Exit{
		{Name: nodeapi.ExitName(3), Proxy: exit3, Inbounds: []string{"in-b"}},
		{Name: nodeapi.ExitName(4), Proxy: exit4, Inbounds: []string{"in-a", nodeapi.RelayListener}},
	}
	if _, err := e.Apply(next); err != nil {
		t.Fatal(err)
	}

	for name, tr := range map[string]*fakeTracker{
		"in-a NODE-3 TCP":  aOldTCP,
		"in-a NODE-3 UDP":  aOldUDP,
		"relay NODE-3 UDP": relayOld,
	} {
		if !tr.closed.Load() {
			t.Errorf("expected old exit tracker %s to be closed", name)
		}
	}
	for name, tr := range map[string]*fakeTracker{
		"in-a NODE-4":  aNew,
		"in-a DIRECT":  aManual,
		"in-b NODE-3":  bOld,
		"relay NODE-4": relayNew,
	} {
		if tr.closed.Load() {
			t.Errorf("tracker %s must stay alive", name)
		}
	}
}

func TestRelayCloseOnUserRemovalAndRelayRemoval(t *testing.T) {
	e, tlsFiles := startCascadeEngine(t)
	ws := []byte(`{"type":"vless","ws-path":"/w","mikan":{"tls":"node"}}`)
	inA := nodeapi.Inbound{Name: "in-a", Port: freePort(t), Config: ws}
	relayTpl := proto.Template{"type": "vless", "reality-config": map[string]any{
		"dest": "www.microsoft.com:443", "private-key": relayKey,
		"short-id": []any{"a1b2c3d4"}, "server-names": []any{"www.microsoft.com"},
	}}
	relayPort1 := freePort(t)
	relayPort2 := freePort(t)
	u2 := nodeapi.Slot{Name: "relay-2", UUID: "0b4ddc4c-7c4f-4a36-9d62-6f1a44b8c4e1"}
	u3 := nodeapi.Slot{Name: "relay-3", UUID: "1c5eed5d-8d5a-4b47-8e73-7a2b55c9d5f2"}
	u5 := nodeapi.Slot{Name: "relay-5", UUID: "49fdcd9f-61ed-49b4-b347-69e0ea4140a2"}
	slot := nodeapi.Slot{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "a"}

	initial := nodeapi.DesiredState{
		Revision: 1,
		Inbounds: []nodeapi.Inbound{inA},
		Slots:    []nodeapi.Slot{slot},
		TLS:      tlsFiles,
		Relay:    &nodeapi.Relay{Port: relayPort1, Config: relayTpl.JSON(), Users: []nodeapi.Slot{u2, u3, u5}},
	}
	if _, err := e.Apply(initial); err != nil {
		t.Fatal(err)
	}

	r2TCP := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-2", C.Chain{"DIRECT"}, nil)
	r2UDP := joinFakeTracker(t, C.UDP, nodeapi.RelayListener, "relay-2", C.Chain{"DIRECT"}, nil)
	r3TCP := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-3", C.Chain{"DIRECT"}, nil)
	r5TCP := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-5", C.Chain{"DIRECT"}, nil)
	regularSameName := joinFakeTracker(t, C.TCP, "in-a", "relay-2", C.Chain{"DIRECT"}, nil)

	// Step 1: remove relay-2 from Relay.Users in place, keeping relay-3 and relay-5.
	step1 := initial
	step1.Revision = 2
	step1.Relay = &nodeapi.Relay{Port: relayPort1, Config: relayTpl.JSON(), Users: []nodeapi.Slot{u3, u5}}
	if _, err := e.Apply(step1); err != nil {
		t.Fatal(err)
	}
	if !r2TCP.closed.Load() || !r2UDP.closed.Load() {
		t.Fatalf("expected removed relay user trackers to be closed: tcp=%v udp=%v", r2TCP.closed.Load(), r2UDP.closed.Load())
	}
	if r3TCP.closed.Load() || r5TCP.closed.Load() {
		t.Fatal("remaining relay source nodes must stay alive")
	}
	if regularSameName.closed.Load() {
		t.Fatal("non-relay inbound tracker must stay alive")
	}

	// Step 2: remove relay-3 while recreating the relay listener (different port, so
	// updateUsersInPlace does not run); cascadeCloseFilter must close relay-3 outside e.mu.
	var unlockedOnUserRemove atomic.Bool
	r3UDP := joinFakeTracker(t, C.UDP, nodeapi.RelayListener, "relay-3", C.Chain{"DIRECT"}, func() {
		if e.mu.TryLock() {
			unlockedOnUserRemove.Store(true)
			e.mu.Unlock()
		}
	})
	step2 := step1
	step2.Revision = 3
	step2.Relay = &nodeapi.Relay{Port: relayPort2, Config: relayTpl.JSON(), Users: []nodeapi.Slot{u5}}
	if _, err := e.Apply(step2); err != nil {
		t.Fatal(err)
	}
	if !r3TCP.closed.Load() || !r3UDP.closed.Load() {
		t.Fatalf("expected relay-3 trackers to close on recreated relay: tcp=%v udp=%v", r3TCP.closed.Load(), r3UDP.closed.Load())
	}
	if !unlockedOnUserRemove.Load() {
		t.Fatal("relay user tracker Close ran while e.mu was still locked")
	}
	if r5TCP.closed.Load() {
		t.Fatal("remaining relay source node relay-5 must stay alive")
	}

	// Step 3: re-key relay-5 while recreating the relay listener; its old tracker must be
	// captured before patchListeners and closed outside e.mu.
	relayPort3 := freePort(t)
	var unlockedOnRekey atomic.Bool
	r5OldKey := joinFakeTracker(t, C.UDP, nodeapi.RelayListener, "relay-5", C.Chain{"DIRECT"}, func() {
		if e.mu.TryLock() {
			unlockedOnRekey.Store(true)
			e.mu.Unlock()
		}
	})
	u5New := nodeapi.Slot{Name: "relay-5", UUID: "5a0ede00-72fe-50c5-c458-7a0f1b5251b3"}
	step3 := step2
	step3.Revision = 4
	step3.Relay = &nodeapi.Relay{Port: relayPort3, Config: relayTpl.JSON(), Users: []nodeapi.Slot{u5New}}
	if _, err := e.Apply(step3); err != nil {
		t.Fatal(err)
	}
	if !r5TCP.closed.Load() || !r5OldKey.closed.Load() {
		t.Fatalf("expected old relay-5 trackers to close on re-key: tcp=%v udp=%v", r5TCP.closed.Load(), r5OldKey.closed.Load())
	}
	if !unlockedOnRekey.Load() {
		t.Fatal("re-keyed relay tracker Close ran while e.mu was still locked")
	}

	// Step 4: remove Relay completely (nil); all remaining relay trackers must close outside e.mu.
	var unlockedOnRelayRemove atomic.Bool
	r5NewTCP := joinFakeTracker(t, C.TCP, nodeapi.RelayListener, "relay-5", C.Chain{"DIRECT"}, nil)
	r5UDP := joinFakeTracker(t, C.UDP, nodeapi.RelayListener, "relay-5", C.Chain{"DIRECT"}, func() {
		if e.mu.TryLock() {
			unlockedOnRelayRemove.Store(true)
			e.mu.Unlock()
		}
	})
	step4 := step3
	step4.Revision = 5
	step4.Relay = nil
	if _, err := e.Apply(step4); err != nil {
		t.Fatal(err)
	}
	if !r5NewTCP.closed.Load() || !r5UDP.closed.Load() {
		t.Fatalf("expected all relay trackers to close when Relay is removed: tcp=%v udp=%v", r5NewTCP.closed.Load(), r5UDP.closed.Load())
	}
	if !unlockedOnRelayRemove.Load() {
		t.Fatal("relay removal tracker Close ran while e.mu was still locked")
	}
	if regularSameName.closed.Load() {
		t.Fatal("non-relay inbound tracker must stay alive when Relay is removed")
	}
}
