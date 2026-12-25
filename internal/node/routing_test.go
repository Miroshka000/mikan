package node

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

const (
	extUUID    = "b1c2d3e4-0000-4000-8000-000000000001"
	realityPub = "kBPI_JRK3J0k3ShNb_g_6R1H4G4sdvIdC6V4hxGjyAw"
	slot1UUID  = "a83de115-cfed-416d-9f72-b0b6463a7c0f"
	slot2UUID  = "49fdcd9f-61ed-49b4-b347-69e0ea4140a2"
)

var testCert = proto.Cert{CertPath: "/tmp/c.pem", KeyPath: "/tmp/k.pem"}

// routingState is a cascade's node (an inbound, WARP, its relay, an exit to node 3) with the
// server's routing: an external proxy of every type, a group of every strategy and rules of
// every kind of condition and way out.
func routingState(t *testing.T) nodeapi.DesiredState {
	t.Helper()
	st := cascadeState(t)
	st.Slots = []nodeapi.Slot{{Name: "s1", UUID: slot1UUID}, {Name: "s2", UUID: slot2UUID}}
	st.Filters = &nodeapi.Filters{Egress: nodeapi.Egress{Domains: []string{"blocked.example"}}}
	st.ExtOutbounds = []nodeapi.ExtOutbound{
		{Name: "EXT-1", Type: nodeapi.ExtSOCKS5, Server: "198.51.100.10", Port: 1080, Secret: "pw", ExtSettings: nodeapi.ExtSettings{Username: "me", UDP: true}},
		{Name: "EXT-2", Type: nodeapi.ExtVLESS, Server: "v.example.com", Port: 443, Secret: extUUID,
			ExtSettings: nodeapi.ExtSettings{Flow: "xtls-rprx-vision", RealityPublicKey: realityPub, RealityShortID: "ab12", SNI: "www.example.com"}},
		{Name: "EXT-3", Type: nodeapi.ExtShadowsocks, Server: "ss.example.com", Port: 8388, Secret: "secret", ExtSettings: nodeapi.ExtSettings{Cipher: "aes-256-gcm", UDP: true}},
		{Name: "EXT-4", Type: nodeapi.ExtHTTP, Server: "h.example.com", Port: 443, IPVersion: nodeapi.IPVersion4, ExtSettings: nodeapi.ExtSettings{TLS: true, SNI: "h.example.com"}},
		{Name: "EXT-5", Type: nodeapi.ExtVLESS, Server: "w.example.com", Port: 443, Secret: extUUID,
			ExtSettings: nodeapi.ExtSettings{Network: "ws", TLS: true, Path: "/ws", Host: "cdn.example.com"}},
		{Name: "EXT-6", Type: nodeapi.ExtVLESS, Server: "g.example.com", Port: 443, Secret: extUUID, ExtSettings: nodeapi.ExtSettings{Network: "grpc", TLS: true, ServiceName: "svc"}},
		{Name: "EXT-7", Type: nodeapi.ExtVLESS, Server: "x.example.com", Port: 443, Secret: extUUID, ExtSettings: nodeapi.ExtSettings{
			RealityPublicKey: realityPub, SNI: "www.example.com", Network: "xhttp", Path: "/xh", Host: "www.example.com", Mode: "stream-up", UDP: true}},
	}
	st.ProxyGroups = []nodeapi.ProxyGroup{
		{Name: "GRP-1", Strategy: nodeapi.GroupFallback, Members: []string{"EXT-1", "NODE-3", "WARP", "DIRECT", "EXT-9"}},
		{Name: "GRP-2", Strategy: nodeapi.GroupURLTest, Members: []string{"EXT-2", "EXT-3"}, ToleranceMs: 100, IntervalSec: 60},
		{Name: "GRP-3", Strategy: nodeapi.GroupLoadBalance, LBStrategy: nodeapi.BalanceRoundRobin, Members: []string{"EXT-4", "EXT-5", "EXT-6", "EXT-7"}},
	}
	st.RoutingRules = []nodeapi.RoutingRule{
		{ID: 1, Domains: []string{"exact.example"}, DomainSuffixes: []string{"suffix.example"}, Target: "EXT-1"},
		{ID: 2, DomainKeywords: []string{"kw"}, DstPorts: []string{"443", "8000-9000"}, Network: "tcp", Target: "GRP-1"},
		{ID: 3, IPCIDRs: []string{"203.0.113.0/24", "2001:db8::/32"}, Inbounds: []string{"in-anytls"}, Target: "GRP-2"},
		{ID: 4, Audience: true, Slots: []string{"s1"}, Invert: true, DomainSuffixes: []string{"keep.example"}, Target: "GRP-3"},
		{ID: 5, DstPorts: []string{"22"}, Target: "NODE-3"},
		{ID: 6, DomainSuffixes: []string{"warp.example"}, Target: nodeapi.RouteWarp},
		{ID: 7, DomainSuffixes: []string{"drop.example"}, Target: nodeapi.RouteReject},
		{ID: 8, Target: nodeapi.RouteDirect},
	}
	return st
}

type parsedConfig struct {
	Proxies []map[string]any `json:"proxies"`
	Groups  []map[string]any `json:"proxy-groups"`
	Rules   []string         `json:"rules"`
}

func readConfig(t *testing.T, raw []byte) parsedConfig {
	t.Helper()
	var cfg parsedConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func byName(list []map[string]any, name string) map[string]any {
	for _, p := range list {
		if p["name"] == name {
			return p
		}
	}
	return nil
}

// The core's own parser takes the routing whole: external proxies of every type dialing their
// servers through the guarded ways, groups of every strategy and the rules. The core never
// downloads a geo base.
func TestRoutingConfigParses(t *testing.T) {
	st := routingState(t)
	rt := planRouting(st, routeEnv{})
	if rt.status.Rules != len(st.RoutingRules) || len(rt.status.Skipped) != 0 {
		t.Fatalf("status: %+v", rt.status)
	}
	raw, _, err := buildConfigCerts(st, testCert, nil, "", rt)
	if err != nil {
		t.Fatal(err)
	}
	cfg := readConfig(t, raw)
	parsed, err := executor.ParseWithBytes(raw)
	if err != nil {
		t.Fatalf("the core refuses the config: %v", err)
	}
	if len(parsed.Rules) != len(cfg.Rules) {
		t.Fatalf("parsed %d rules of %d", len(parsed.Rules), len(cfg.Rules))
	}
	for _, name := range []string{"EXT-1", "EXT-2", "EXT-3", "EXT-4", "EXT-5", "EXT-6", "EXT-7", "GRP-1", "GRP-2", "GRP-3", guardedPrefix, guardedWay(nodeapi.IPVersion4)} {
		if _, ok := parsed.Proxies[name]; !ok {
			t.Errorf("%s is not in the core's config", name)
		}
	}
	if way := byName(cfg.Proxies, "EXT-1")["dialer-proxy"]; way != guardedPrefix {
		t.Errorf("EXT-1 dials through %v", way)
	}
	if way := byName(cfg.Proxies, "EXT-4")["dialer-proxy"]; way != guardedWay(nodeapi.IPVersion4) {
		t.Errorf("EXT-4 dials through %v", way)
	}
	if got := jsonOf(byName(cfg.Groups, "GRP-1")["proxies"]); got != `["EXT-1","NODE-3","WARP","mikan~direct"]` {
		t.Errorf("GRP-1's members: %s", got)
	}
	if g := parsed.General; g.GeodataMode || g.GeoAutoUpdate || g.GeoXUrl.GeoSite != deadGeoURL || g.GeoXUrl.Mmdb != deadGeoURL {
		t.Errorf("the core may download geo bases: %+v %+v", g.GeoXUrl, g.GeoAutoUpdate)
	}
}

func jsonOf(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// The routing's rules come after every REJECT rule of the node and before the cascades and
// WARP: no rule of it, inverted, for every connection or straight out, opens a private
// network, port 25 or a blocked site.
func TestRoutingComesAfterTheNodesRejects(t *testing.T) {
	st := routingState(t)
	raw, _, err := buildConfig(st, testCert, false, "")
	if err != nil {
		t.Fatal(err)
	}
	lines := readConfig(t, raw).Rules
	first := slices.IndexFunc(lines, func(r string) bool { return strings.HasSuffix(r, ",EXT-1") })
	reject := slices.Index(lines, "DOMAIN-SUFFIX,blocked.example,REJECT")
	exit := slices.Index(lines, "IN-NAME,"+nodeapi.RelayListener+",NODE-3")
	warp := slices.Index(lines, "DOMAIN-SUFFIX,openai.com,WARP")
	if first < 0 || reject < 0 || exit < 0 || warp < 0 || !(reject < first && first+len(st.RoutingRules) == exit && exit < warp) {
		t.Fatalf("order (routing %d, egress %d, exit %d, warp %d):\n%s", first, reject, exit, warp, strings.Join(lines, "\n"))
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
		{"the loopback", C.Metadata{DstIP: mustAddr("127.0.0.1"), DstPort: 443, InUser: "s2"}, "REJECT"},
		{"the metadata service", C.Metadata{DstIP: mustAddr("169.254.169.254"), DstPort: 80, InUser: "s1"}, "REJECT"},
		{"port 25", C.Metadata{Host: "mail.example", DstPort: 25, InUser: "s2"}, "REJECT"},
		{"a blocked site", C.Metadata{Host: "www.blocked.example", DstPort: 443, InUser: "s1"}, "REJECT"},
		{"a rule's site", C.Metadata{Host: "a.suffix.example", DstPort: 443, InUser: "s2"}, "EXT-1"},
		// The inverted rule turns its traffic around, not its clients: its client's other
		// sites, and nothing of another client's.
		{"the inverted rule", C.Metadata{Host: "else.example", DstPort: 80, InUser: "s1"}, "GRP-3"},
		{"the inverted rule, another client", C.Metadata{Host: "else.example", DstPort: 80, InUser: "s2"}, "DIRECT"},
		{"everything else", C.Metadata{Host: "keep.example", DstPort: 80, InUser: "s1"}, "DIRECT"},
		{"the relay goes its way", C.Metadata{InName: nodeapi.RelayListener, Host: "a.suffix.example", DstPort: 443}, "NODE-3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.m
			if m.NetWork == 0 {
				m.NetWork = C.TCP
			}
			if got := firstMatch(t, cfg.Rules, &m); got != tc.want {
				t.Fatalf("matched %s, want %s", got, tc.want)
			}
		})
	}
}

func firstMatch(t *testing.T, rules []C.Rule, m *C.Metadata) string {
	t.Helper()
	for _, r := range rules {
		if ok, target := r.Match(m, C.RuleMatchHelper{}); ok {
			return target
		}
	}
	t.Fatal("no rule matched")
	return ""
}

// route is where the node's rules send m, a test bench's node (no private rules).
func route(t *testing.T, st nodeapi.DesiredState, m C.Metadata) string {
	t.Helper()
	raw, _, err := buildConfig(st, testCert, true, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		t.Fatalf("the core refuses the config: %v", err)
	}
	if m.NetWork == 0 {
		m.NetWork = C.TCP
	}
	return firstMatch(t, cfg.Rules, &m)
}

// One rule: any destination of its lists, and every other condition it sets; inverted, the
// other way round; for the relayed traffic only as a transit rule that decides by the
// connection alone, never as any other, inverted or for every connection alike.
func TestRoutingRuleConditions(t *testing.T) {
	base := nodeapi.DesiredState{
		Inbounds: cascadeState(t).Inbounds,
		Slots:    []nodeapi.Slot{{Name: "s1", UUID: slot1UUID}, {Name: "s2", UUID: slot2UUID}},
		Relay:    cascadeState(t).Relay,
	}
	rule := func(r nodeapi.RoutingRule) nodeapi.DesiredState {
		st := base
		r.Target = nodeapi.RouteReject
		st.RoutingRules = []nodeapi.RoutingRule{r}
		return st
	}
	in := "in-anytls"
	for _, tc := range []struct {
		name string
		rule nodeapi.RoutingRule
		m    C.Metadata
		want bool
	}{
		{"an exact name", nodeapi.RoutingRule{Domains: []string{"exact.example"}}, C.Metadata{Host: "exact.example"}, true},
		{"not its subdomain", nodeapi.RoutingRule{Domains: []string{"exact.example"}}, C.Metadata{Host: "a.exact.example"}, false},
		{"a suffix", nodeapi.RoutingRule{DomainSuffixes: []string{"*.Suffix.example"}}, C.Metadata{Host: "a.suffix.example"}, true},
		{"a keyword", nodeapi.RoutingRule{DomainKeywords: []string{"tube"}}, C.Metadata{Host: "www.youtube.com"}, true},
		{"the sniffed name", nodeapi.RoutingRule{DomainSuffixes: []string{"suffix.example"}}, C.Metadata{DstIP: mustAddr("198.51.100.1"), SniffHost: "x.suffix.example"}, true},
		{"a network", nodeapi.RoutingRule{IPCIDRs: []string{"203.0.113.7/24"}}, C.Metadata{DstIP: mustAddr("203.0.113.9")}, true},
		{"an IPv6 network", nodeapi.RoutingRule{IPCIDRs: []string{"2001:db8::/32"}}, C.Metadata{DstIP: mustAddr("2001:db8::5")}, true},
		{"any list", nodeapi.RoutingRule{Domains: []string{"a.example"}, IPCIDRs: []string{"203.0.113.0/24"}}, C.Metadata{DstIP: mustAddr("203.0.113.9")}, true},
		{"a port", nodeapi.RoutingRule{DstPorts: []string{"22", "8000-9000"}}, C.Metadata{DstPort: 8443}, true},
		{"another port", nodeapi.RoutingRule{DstPorts: []string{"22", "8000-9000"}}, C.Metadata{DstPort: 443}, false},
		{"the network", nodeapi.RoutingRule{Network: "udp"}, C.Metadata{NetWork: C.UDP}, true},
		{"another network", nodeapi.RoutingRule{Network: "udp"}, C.Metadata{NetWork: C.TCP}, false},
		{"the inbound", nodeapi.RoutingRule{Inbounds: []string{in, "in-gone"}}, C.Metadata{InName: in}, true},
		{"another inbound", nodeapi.RoutingRule{Inbounds: []string{in}}, C.Metadata{InName: "in-other"}, false},
		{"the client", nodeapi.RoutingRule{Audience: true, Slots: []string{"s1"}}, C.Metadata{InUser: "s1"}, true},
		{"the client by UUID", nodeapi.RoutingRule{Audience: true, Slots: []string{"s1"}}, C.Metadata{InUser: slot1UUID}, true},
		{"another client", nodeapi.RoutingRule{Audience: true, Slots: []string{"s1"}}, C.Metadata{InUser: "s2"}, false},
		{"every condition", nodeapi.RoutingRule{DomainSuffixes: []string{"a.example"}, DstPorts: []string{"443"}, Network: "tcp", Inbounds: []string{in}, Audience: true, Slots: []string{"s1"}},
			C.Metadata{Host: "a.example", DstPort: 443, InName: in, InUser: "s1"}, true},
		{"but one", nodeapi.RoutingRule{DomainSuffixes: []string{"a.example"}, DstPorts: []string{"443"}, Network: "tcp", Inbounds: []string{in}, Audience: true, Slots: []string{"s1"}},
			C.Metadata{Host: "a.example", DstPort: 443, InName: in, InUser: "s2"}, false},
		{"inverted", nodeapi.RoutingRule{Invert: true, DomainSuffixes: []string{"a.example"}}, C.Metadata{Host: "b.example"}, true},
		{"inverted, its own site", nodeapi.RoutingRule{Invert: true, DomainSuffixes: []string{"a.example"}}, C.Metadata{Host: "a.example"}, false},
		{"inverted, its client", nodeapi.RoutingRule{Invert: true, DomainSuffixes: []string{"a.example"}, Audience: true, Slots: []string{"s1"}},
			C.Metadata{Host: "b.example", InUser: "s1"}, true},
		{"inverted, not its client", nodeapi.RoutingRule{Invert: true, DomainSuffixes: []string{"a.example"}, Audience: true, Slots: []string{"s1"}},
			C.Metadata{Host: "b.example", InUser: "s2"}, false},
		{"inverted, not its inbound", nodeapi.RoutingRule{Invert: true, DstPorts: []string{"443"}, Inbounds: []string{in}},
			C.Metadata{DstPort: 80, InName: "in-other"}, false},
		{"every connection", nodeapi.RoutingRule{}, C.Metadata{Host: "any.example"}, true},
		{"not the relay", nodeapi.RoutingRule{}, C.Metadata{InName: nodeapi.RelayListener, Host: "any.example"}, false},
		{"not the relay, inverted", nodeapi.RoutingRule{Invert: true, DomainSuffixes: []string{"a.example"}}, C.Metadata{InName: nodeapi.RelayListener, Host: "b.example"}, false},
		{"transit, the relay", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}}, C.Metadata{InName: nodeapi.RelayListener, Host: "a.example"}, true},
		{"transit, its own users still", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}}, C.Metadata{InName: in, Host: "a.example"}, true},
		{"transit, inverted, the relay", nodeapi.RoutingRule{Transit: true, Invert: true, DomainSuffixes: []string{"a.example"}}, C.Metadata{InName: nodeapi.RelayListener, Host: "b.example"}, true},
		{"transit, inverted, the relay to its own site", nodeapi.RoutingRule{Transit: true, Invert: true, DomainSuffixes: []string{"a.example"}}, C.Metadata{InName: nodeapi.RelayListener, Host: "a.example"}, false},
		{"transit by a port, the relay", nodeapi.RoutingRule{Transit: true, DstPorts: []string{"443"}}, C.Metadata{InName: nodeapi.RelayListener, DstPort: 443}, true},
		{"transit by the network, the relay", nodeapi.RoutingRule{Transit: true, Network: "udp"}, C.Metadata{InName: nodeapi.RelayListener, NetWork: C.UDP}, true},
		{"transit for a client, not the relay", nodeapi.RoutingRule{Transit: true, DomainSuffixes: []string{"a.example"}, Audience: true, Slots: []string{"s1"}},
			C.Metadata{InName: nodeapi.RelayListener, InUser: "s1", Host: "a.example"}, false},
		{"transit for every connection, not the relay", nodeapi.RoutingRule{Transit: true}, C.Metadata{InName: nodeapi.RelayListener, Host: "any.example"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := route(t, rule(tc.rule), tc.m) == "REJECT"; got != tc.want {
				t.Fatalf("matched %v, want %v", got, tc.want)
			}
		})
	}
}

// A rule whose way out the node does not have fails closed, as REJECT, and says so; a group
// without a way out is left out, a member without one dropped. Nothing ever leaves straight
// out in place of a missing way.
func TestRoutingFailsClosed(t *testing.T) {
	st := routingState(t)
	st.Warp = nil
	st.ExtOutbounds = append(st.ExtOutbounds[:1:1],
		nodeapi.ExtOutbound{Name: "EXT-2", Type: nodeapi.ExtSOCKS5, Server: "10.0.0.1", Port: 1080}, // private: not on a node
		nodeapi.ExtOutbound{Name: "EXT-3", Type: nodeapi.ExtSOCKS5, Server: "proxy.example.com", Port: 1080},
	)
	st.ProxyGroups = []nodeapi.ProxyGroup{
		{Name: "GRP-1", Strategy: nodeapi.GroupFallback, Members: []string{"EXT-1", "WARP", "EXT-2", "NODE-9", "REJECT", "GRP-2"}},
		{Name: "GRP-2", Strategy: nodeapi.GroupURLTest, Members: []string{"EXT-2", "WARP"}},
		{Name: "GRP-3", Strategy: nodeapi.GroupFallback, Members: []string{"EXT-3"}, TestURL: "https://test.example.com/204"},
	}
	st.RoutingRules = []nodeapi.RoutingRule{
		{ID: 1, DomainSuffixes: []string{"a.example"}, Target: "GRP-1"},
		{ID: 2, DomainSuffixes: []string{"b.example"}, Target: "GRP-2"},
		{ID: 3, DomainSuffixes: []string{"c.example"}, Target: "EXT-2"},
		{ID: 4, DomainSuffixes: []string{"d.example"}, Target: "EXT-7"},
		{ID: 5, DomainSuffixes: []string{"e.example"}, Target: "NODE-9"},
		{ID: 6, DomainSuffixes: []string{"f.example"}, Target: nodeapi.RouteWarp},
		{ID: 7, DomainSuffixes: []string{"g.example"}, Target: "GRP-3"},
		{ID: 8, DomainSuffixes: []string{"h.example"}, Target: "EXT-3"},
		{ID: 9, DomainSuffixes: []string{"i.example"}, Target: "PROXY"},
	}
	rt := planRouting(st, routeEnv{private: map[string]bool{"proxy.example.com": true, "test.example.com": true}})
	want := []nodeapi.RoutingSkip{
		{Name: "EXT-2", Reason: nodeapi.SkipInvalid},
		{Name: "EXT-3", Reason: nodeapi.SkipExtPrivate},
		{Name: "GRP-2", Reason: nodeapi.SkipTargetMissing},
		{Name: "GRP-3", Reason: nodeapi.SkipTargetMissing},
		{Rule: 2, Reason: nodeapi.SkipTargetMissing}, {Rule: 3, Reason: nodeapi.SkipTargetMissing},
		{Rule: 4, Reason: nodeapi.SkipTargetMissing}, {Rule: 5, Reason: nodeapi.SkipTargetMissing},
		{Rule: 6, Reason: nodeapi.SkipTargetMissing}, {Rule: 7, Reason: nodeapi.SkipTargetMissing},
		{Rule: 8, Reason: nodeapi.SkipTargetMissing}, {Rule: 9, Reason: nodeapi.SkipTargetMissing},
	}
	if !slices.Equal(rt.status.Skipped, want) || rt.status.Rules != 9 {
		t.Fatalf("status: %+v", rt.status)
	}
	for i, line := range rt.rules {
		target := line[strings.LastIndex(line, ",")+1:]
		if wantTarget := map[int]string{0: "GRP-1"}[i]; wantTarget == "" && target != "REJECT" || wantTarget != "" && target != wantTarget {
			t.Errorf("rule %d goes to %s: %s", i+1, target, line)
		}
	}
	if len(rt.groups) != 1 || jsonOf(rt.groups[0]["proxies"]) != `["EXT-1"]` {
		t.Fatalf("groups: %v", rt.groups)
	}
	raw, _, err := buildConfigCerts(st, testCert, nil, "", rt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := executor.ParseWithBytes(raw); err != nil {
		t.Fatalf("the core refuses the config: %v", err)
	}
}

// A value that does not pass the checks leaves its rule out, whole: it can neither open another
// rule nor turn its rule into one for every connection. So does a rule whose base is missing,
// or whose base has not a category or a code it names.
func TestRoutingLeavesOutWhatItCannotWrite(t *testing.T) {
	base := routingState(t)
	sites := &geoHeld{sha: map[string]string{nodeapi.GeoSite: "aa"}, names: map[string]map[string]bool{nodeapi.GeoSite: {"cn": true, "google": true}}}
	both := sites.with(nodeapi.GeoIP, "bb", map[string]bool{"ru": true})
	geo := &nodeapi.GeoAssets{Geosite: &nodeapi.GeoAsset{SHA256: "aa"}, GeoIP: &nodeapi.GeoAsset{SHA256: "bb"}}
	for _, tc := range []struct {
		name string
		rule nodeapi.RoutingRule
		geo  *geoHeld
		want string // the reason; "" for a rule that is written, "-" for one left out unreported
	}{
		{"a comma", nodeapi.RoutingRule{DomainSuffixes: []string{"a.example,DIRECT"}}, nil, nodeapi.SkipInvalid},
		{"a bracket", nodeapi.RoutingRule{DomainKeywords: []string{"a)"}}, nil, nodeapi.SkipInvalid},
		{"one bad entry of many", nodeapi.RoutingRule{Domains: []string{"good.example", "bad example"}}, nil, nodeapi.SkipInvalid},
		{"a bad network", nodeapi.RoutingRule{IPCIDRs: []string{"10.0.0.0/33"}}, nil, nodeapi.SkipInvalid},
		{"a bad port", nodeapi.RoutingRule{DstPorts: []string{"+25"}}, nil, nodeapi.SkipInvalid},
		{"a bad protocol", nodeapi.RoutingRule{Network: "icmp"}, nil, nodeapi.SkipInvalid},
		{"a bad inbound", nodeapi.RoutingRule{Inbounds: []string{"in/x"}}, nil, nodeapi.SkipInvalid},
		{"inverted, no condition", nodeapi.RoutingRule{Invert: true}, nil, nodeapi.SkipInvalid},
		{"inverted, its clients alone", nodeapi.RoutingRule{Invert: true, Audience: true, Slots: []string{"s1"}}, nil, nodeapi.SkipInvalid},
		{"no geosite base", nodeapi.RoutingRule{Geosites: []string{"google"}}, nil, nodeapi.SkipGeoMissing},
		{"another geosite base", nodeapi.RoutingRule{Geosites: []string{"google"}}, &geoHeld{sha: map[string]string{nodeapi.GeoSite: "cc"}}, nodeapi.SkipGeoMissing},
		{"a category the base has not", nodeapi.RoutingRule{Geosites: []string{"youtube"}}, sites, nodeapi.SkipGeoMissing},
		{"one category of two the base has not", nodeapi.RoutingRule{Geosites: []string{"google", "youtube@ads"}}, sites, nodeapi.SkipGeoMissing},
		{"a category of the base", nodeapi.RoutingRule{Geosites: []string{"google@cn"}}, sites, ""},
		{"no geoip base", nodeapi.RoutingRule{GeoIPs: []string{"ru"}}, sites, nodeapi.SkipGeoMissing},
		{"a code the base has not", nodeapi.RoutingRule{GeoIPs: []string{"ru", "US"}}, both, nodeapi.SkipGeoMissing},
		{"a code of the base", nodeapi.RoutingRule{GeoIPs: []string{"RU"}, Geosites: []string{"cn"}}, both, ""},
		{"lan, which needs no code", nodeapi.RoutingRule{GeoIPs: []string{"lan"}}, both, ""},
		{"no client here", nodeapi.RoutingRule{Audience: true, Slots: []string{"s9"}}, nil, "-"},
		{"no inbound here", nodeapi.RoutingRule{Inbounds: []string{"in-gone"}}, nil, "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := base
			st.Geo = geo
			tc.rule.ID, tc.rule.Target = 5, "EXT-1"
			st.RoutingRules = []nodeapi.RoutingRule{tc.rule}
			rt := planRouting(st, routeEnv{geo: tc.geo})
			switch tc.want {
			case "":
				if len(rt.rules) != 1 || len(rt.status.Skipped) != 0 {
					t.Fatalf("not written: %+v %v", rt.status, rt.rules)
				}
			case "-":
				if len(rt.rules) != 0 || len(rt.status.Skipped) != 0 {
					t.Fatalf("%+v %v", rt.status, rt.rules)
				}
			default:
				if len(rt.rules) != 0 || !slices.Equal(rt.status.Skipped, []nodeapi.RoutingSkip{{Rule: 5, Reason: tc.want}}) {
					t.Fatalf("%+v %v", rt.status, rt.rules)
				}
			}
			// A rule left out needs no outbound: none is written for nothing.
			if len(rt.rules) == 0 && (len(rt.proxies) != 0 || len(rt.groups) != 0) {
				t.Fatalf("outbounds for no rule: %v %v", rt.proxies, rt.groups)
			}
		})
	}
}

// A group's test URL that leads into the node's network, or does not pass the check, gives way
// to the default one.
func TestRoutingTestURL(t *testing.T) {
	st := routingState(t)
	st.ProxyGroups[0].TestURL = "https://check.example.com/204"
	st.ProxyGroups[1].TestURL = "http://127.0.0.1/"
	st.ProxyGroups[2].TestURL = "https://ok.example.com/generate_204"
	rt := planRouting(st, routeEnv{private: map[string]bool{"check.example.com": true}})
	for name, want := range map[string]string{"GRP-1": nodeapi.DefaultTestURL, "GRP-2": nodeapi.DefaultTestURL, "GRP-3": "https://ok.example.com/generate_204"} {
		if got := byName(rt.groups, name)["url"]; got != want {
			t.Errorf("%s tests with %v, want %s", name, got, want)
		}
	}
	want := []nodeapi.RoutingSkip{{Name: "GRP-1", Reason: nodeapi.SkipTestURLPrivate}, {Name: "GRP-2", Reason: nodeapi.SkipInvalid}}
	if !slices.Equal(rt.status.Skipped, want) {
		t.Fatalf("skipped: %+v", rt.status.Skipped)
	}
}

// The scoped network rules pin the destination of their clients on every way off the node,
// the routing's external proxies and groups among them.
func TestDestinationChecksCoverTheRouting(t *testing.T) {
	st := routingState(t)
	st.Filters.Egress.Scoped = []nodeapi.ScopedEgress{{Kind: "network", Value: "192.0.2.0/24", Scope: "only", Slots: []string{"s1"}}}
	raw, _, err := buildConfig(st, testCert, true, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	installDestinationChecks(cfg.Rules, scopedSubjects(st, "network"))
	checked := map[string]bool{}
	for _, r := range cfg.Rules {
		if _, ok := r.(checkedAddressRule); ok {
			checked[r.Adapter()] = true
		}
	}
	for _, name := range []string{"EXT-1", "GRP-1", "GRP-2", "GRP-3", "NODE-3", "WARP", "DIRECT"} {
		if !checked[name] {
			t.Errorf("the rules to %s are not checked", name)
		}
	}
	addr := mustAddr("198.51.100.7")
	m := &C.Metadata{NetWork: C.TCP, InUser: "s1", Host: "a.suffix.example", DstPort: 443}
	got := ""
	for _, r := range cfg.Rules {
		if ok, target := r.Match(m, C.RuleMatchHelper{ResolveIP: func() { m.DstIP = addr }}); ok {
			got = target
			break
		}
	}
	if got != "EXT-1" || m.Host != "" || m.DstIP != addr || m.RuleHost() != "a.suffix.example" {
		t.Fatalf("matched %s with %+v", got, m)
	}
}

// The clients of a rule that decides a UDP packet by its destination get a UDP session per
// destination, everyone for a rule without clients; a rule of TCP alone gives no one such
// sessions. The pinned ones stay those of the scoped network rules, or the exits' DNS of every
// cascade would go.
func TestRoutingSubjects(t *testing.T) {
	st := routingState(t)
	st.Filters = nil
	st.RoutingRules = []nodeapi.RoutingRule{
		{ID: 1, Audience: true, Slots: []string{"s1"}, DomainSuffixes: []string{"a.example"}, Target: "EXT-1"},
		{ID: 2, Audience: true, Slots: []string{"s2"}, Inbounds: []string{"in-anytls"}, Target: "EXT-1"},
	}
	udp := udpSubjects(st, planRouting(st, routeEnv{}))
	named := func(s *subjects, user string) bool { return s.has(&C.Metadata{InUser: user}) }
	if udp == nil || !named(udp, "s1") || !named(udp, slot1UUID) || named(udp, "s2") || udp.has(&C.Metadata{InName: nodeapi.RelayListener, InUser: "s1"}) {
		t.Fatalf("UDP subjects: %+v", udp)
	}
	if scopedSubjects(st, "network") != nil {
		t.Fatal("the routing pins destinations")
	}
	st.RoutingRules = append(st.RoutingRules, nodeapi.RoutingRule{ID: 3, DstPorts: []string{"443"}, Target: "EXT-1"})
	if udp := udpSubjects(st, planRouting(st, routeEnv{})); !named(udp, "s2") || !named(udp, "") {
		t.Fatal("a rule for everyone with a destination gives everyone sessions per destination")
	}
	st.RoutingRules = st.RoutingRules[1:2]
	if udpSubjects(st, planRouting(st, routeEnv{})) != nil {
		t.Fatal("a rule without a destination changed the UDP sessions")
	}
	for _, r := range []nodeapi.RoutingRule{
		{ID: 4, DstPorts: []string{"443"}, Network: "tcp", Target: "EXT-1"},
		{ID: 4, Invert: true, DstPorts: []string{"443"}, Network: "tcp", Target: "EXT-1"},
		{ID: 4, Audience: true, Slots: []string{"s1"}, DstPorts: []string{"443"}, Network: "tcp", Target: "EXT-1"},
	} {
		st.RoutingRules = []nodeapi.RoutingRule{r}
		if udpSubjects(st, planRouting(st, routeEnv{})) != nil {
			t.Fatalf("a rule of TCP alone changed the UDP sessions: %+v", r)
		}
	}
	st.RoutingRules = []nodeapi.RoutingRule{{ID: 5, DstPorts: []string{"443"}, Network: "udp", Target: "EXT-1"}}
	if !named(udpSubjects(st, planRouting(st, routeEnv{})), "") {
		t.Fatal("a rule of UDP by the destination gives no one sessions per destination")
	}
}

// A rule by the names of sites has the node read them when its exit DNS does not, without
// changing where a connection goes.
func TestRoutingSniffsTheNames(t *testing.T) {
	st := routingState(t)
	rt := planRouting(st, routeEnv{})
	if !rt.sniff || !rt.status.Sniffing {
		t.Fatal("the routing does not sniff")
	}
	raw, _, err := buildConfigCerts(st, testCert, nil, "", rt)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Sniffer.Enable || len(cfg.Sniffer.Sniffers) != 3 {
		t.Fatalf("sniffer: %+v", cfg.Sniffer)
	}
	for typ, s := range cfg.Sniffer.Sniffers {
		if s.OverrideDest {
			t.Fatalf("%v overrides the destination", typ)
		}
	}
	if exitDNSKey(st.DNS, true) == exitDNSKey(st.DNS, false) {
		t.Fatal("the key misses the routing's sniffer")
	}
	st.DNS = &nodeapi.ExitDNS{Sniff: true}
	if rt := planRouting(st, routeEnv{}); rt.status.Sniffing || snifferConfig(st.DNS, rt.sniff)["override-destination"] != true {
		t.Fatal("the exit DNS sniffs and overrides already")
	}
	st.DNS = nil
	st.RoutingRules = []nodeapi.RoutingRule{{ID: 1, IPCIDRs: []string{"203.0.113.0/24"}, Target: "EXT-1"}}
	if planRouting(st, routeEnv{}).sniff {
		t.Fatal("a rule by addresses sniffs")
	}
}

// The outbounds are swapped when the routing's change, the look at their names included, and
// only then: a rule alone reloads the rules.
func TestRoutingKeys(t *testing.T) {
	st := routingState(t)
	key := func(st nodeapi.DesiredState, env routeEnv) (string, string) {
		rt := planRouting(st, env)
		return outboundKey(st, rt), rulesKey(st, rt)
	}
	out, rules := key(st, routeEnv{})
	moved := routingState(t)
	moved.RoutingRules[0].DomainSuffixes = []string{"other.example"}
	if o, r := key(moved, routeEnv{}); o != out || r == rules {
		t.Fatal("a rule's change must reload the rules alone")
	}
	changed := routingState(t)
	changed.ExtOutbounds[0].Port = 1081
	if o, _ := key(changed, routeEnv{}); o == out {
		t.Fatal("an external proxy's change must swap the outbounds")
	}
	if o, _ := key(st, routeEnv{private: map[string]bool{"v.example.com": true}}); o == out {
		t.Fatal("a name that led into the node's network must swap the outbounds")
	}
	if o, _ := key(st, routeEnv{private: map[string]bool{"unrelated.example": true}}); o != out {
		t.Fatal("a look at nothing the routing uses swapped the outbounds")
	}
}

func TestLookupPrivate(t *testing.T) {
	answers := map[string][]netip.Addr{
		"public.example":  {mustAddr("203.0.113.1")},
		"private.example": {mustAddr("203.0.113.1"), mustAddr("10.0.0.1")},
		"loop.example":    {mustAddr("::1")},
	}
	got := lookupPrivate(t.Context(), []string{"public.example", "private.example", "loop.example", "gone.example"},
		func(_ context.Context, host string) ([]netip.Addr, error) {
			if a, ok := answers[host]; ok {
				return a, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		})
	if len(got) != 2 || !got["private.example"] || !got["loop.example"] {
		t.Fatalf("private: %v", got)
	}
	st := routingState(t)
	st.ProxyGroups[0].TestURL = "https://check.example.com/x"
	hosts := routingHosts(st)
	want := []string{"v.example.com", "ss.example.com", "h.example.com", "w.example.com", "g.example.com", "x.example.com", "check.example.com"}
	if !slices.Equal(hosts, want) {
		t.Fatalf("hosts: %v", hosts)
	}
}
