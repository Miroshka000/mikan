package nodesync

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// fakeGeo is the panel's geo bases: each kind's content, or none.
type fakeGeo map[string][]byte

func (g fakeGeo) Asset(kind string) (nodeapi.GeoAsset, bool) {
	b, ok := g[kind]
	return nodeapi.GeoAsset{SHA256: "sha-" + string(b), Size: int64(len(b))}, ok
}

func (g fakeGeo) Open(kind string) (io.ReadCloser, nodeapi.GeoAsset, error) {
	a, ok := g.Asset(kind)
	if !ok {
		return nil, a, errors.New("no base")
	}
	return io.NopCloser(bytes.NewReader(g[kind])), a, nil
}

// routingFixture is node 1's routing: two profiles' rules of every kind of target and
// condition, three groups (one off), three external proxies (one off).
func routingFixture() (domain.NodeRouting, map[int64]string, func() *audience) {
	nr := domain.NodeRouting{
		Rules: []domain.NodeRule{
			{ID: 11, Match: domain.RuleMatch{DomainSuffixes: []string{"a.example"}, InboundIDs: []int64{102, 101, 999}}, TargetKind: domain.TargetGroup, TargetID: 2},
			{ID: 12, Match: domain.RuleMatch{GeoIPs: []string{"cn"}, InboundIDs: []int64{999}}, TargetKind: domain.TargetExt, TargetID: 5},
			{ID: 13, Match: domain.RuleMatch{Geosites: []string{"google"}, TariffIDs: []int64{7}}, TargetKind: domain.TargetNode, TargetID: 3},
			{ID: 14, Match: domain.RuleMatch{UserIDs: []int64{42}}, TargetKind: domain.TargetExt, TargetID: 6},
			{ID: 15, Match: domain.RuleMatch{DstPorts: []string{"53"}, Invert: true}, TargetKind: domain.TargetNode, TargetID: 1},
			{ID: 16, Match: domain.RuleMatch{DstPorts: []string{"22"}}, TargetKind: domain.TargetGroup, TargetID: 4},
			{ID: 17, Match: domain.RuleMatch{Network: "udp"}, TargetKind: domain.TargetExt, TargetID: 9},
			{ID: 18, TargetKind: domain.TargetReject},
			{ID: 19, Match: domain.RuleMatch{DomainKeywords: []string{"kw"}}, TargetKind: domain.TargetWarp},
			{ID: 20, Match: domain.RuleMatch{DomainKeywords: []string{"d"}}, TargetKind: "newer"},
		},
		Groups: map[int64]domain.EgressGroup{
			2: {ID: 2, Strategy: nodeapi.GroupURLTest, Enabled: true, TestURL: "https://t.example/", IntervalSec: 60, ToleranceMs: 80,
				Members: []string{"node:1", "direct", "ext:5", "node:4", "warp", "bad", "node:03", "ext:8"}},
			4: {ID: 4, Strategy: nodeapi.GroupFallback, Enabled: false, Members: []string{"ext:10"}},
			3: {ID: 3, Strategy: nodeapi.GroupLoadBalance, Enabled: true, Members: []string{"ext:11"}},
		},
		Outbounds: map[int64]domain.EgressOutboundSecret{
			5: {EgressOutbound: domain.EgressOutbound{ID: 5, Type: nodeapi.ExtSOCKS5, Server: "P5.Example.com.", Port: 1080, Enabled: true}},
			6: {EgressOutbound: domain.EgressOutbound{ID: 6, Type: nodeapi.ExtSOCKS5, Server: "p6.example.com", Port: 1080, Enabled: false}},
			8: {EgressOutbound: domain.EgressOutbound{ID: 8, Type: nodeapi.ExtShadowsocks, Server: "p8.example.com", Port: 8388, Enabled: true,
				Config: nodeapi.ExtSettings{Cipher: "aes-256-gcm", Flow: "dropped by the type"}}, Secret: "pw"},
			11: {EgressOutbound: domain.EgressOutbound{ID: 11, Type: nodeapi.ExtSOCKS5, Server: "p11.example.com", Port: 1, Enabled: true}},
		},
	}
	inbounds := map[int64]string{101: "in-b", 102: "in-a"}
	users := []db.User{{ID: 42}, {ID: 43, TariffID: sql.NullInt64{Int64: 7, Valid: true}}}
	owners := []db.ListSlotUsersRow{{UserID: 42, SlotName: "u42"}, {UserID: 42, SlotName: "u42-phone"}, {UserID: 43, SlotName: "u43"}}
	aud := func() *audience { return newAudience(users, owners, domain.ServerBook{}) }
	return nr, inbounds, aud
}

// A node gets its rules in order, resolved for it, with exactly the groups, external proxies
// and other nodes they reach, its own node as DIRECT, and the geo bases its rules need, a rule
// that matches nobody here included (the API's geo_pending counts it).
func TestBuildRouting(t *testing.T) {
	nr, inbounds, aud := routingFixture()
	bases := fakeGeo{nodeapi.GeoSite: []byte("site"), nodeapi.GeoIP: []byte("ip")}
	r := buildRouting(1, nr, inbounds, aud, bases, false)
	type ruleView struct {
		ID       int64
		Target   string
		Inbounds []string
		Slots    []string
	}
	var got []ruleView
	for _, rule := range r.rules {
		got = append(got, ruleView{rule.ID, rule.Target, rule.Inbounds, rule.Slots})
	}
	want := []ruleView{
		{11, "GRP-2", []string{"in-a", "in-b"}, nil},
		{13, "NODE-3", nil, []string{"u43"}},
		{14, "EXT-6", nil, []string{"u42", "u42-phone"}},
		{15, "DIRECT", nil, nil},
		{16, "GRP-4", nil, nil},
		{17, "EXT-9", nil, nil},
		{18, "REJECT", nil, nil},
		{19, "WARP", nil, nil},
		{20, "REJECT", nil, nil},
	}
	if jsonOf(got) != jsonOf(want) {
		t.Fatalf("rules:\n%s\nwant:\n%s", jsonOf(got), jsonOf(want))
	}
	if !r.rules[1].Audience || r.rules[0].Audience || !r.rules[3].Invert {
		t.Fatalf("flags: %+v", r.rules)
	}
	if len(r.groups) != 1 || r.groups[0].Name != "GRP-2" || r.groups[0].TestURL != "https://t.example/" || r.groups[0].ToleranceMs != 80 ||
		!slices.Equal(r.groups[0].Members, []string{"DIRECT", "EXT-5", "NODE-4", "WARP", "EXT-8"}) {
		t.Fatalf("groups: %+v", r.groups)
	}
	var exts []string
	for _, e := range r.exts {
		exts = append(exts, e.Name+"@"+e.Server)
	}
	if !slices.Equal(exts, []string{"EXT-5@p5.example.com", "EXT-8@p8.example.com"}) || r.exts[1].Secret != "pw" || r.exts[1].Flow != "" {
		t.Fatalf("external proxies: %v %+v", exts, r.exts)
	}
	if !slices.Equal(r.exits, []int64{3, 4}) {
		t.Fatalf("exits: %v", r.exits)
	}
	if r.geo == nil || r.geo.Geosite == nil || r.geo.Geosite.SHA256 != "sha-site" || r.geo.GeoIP == nil || r.geo.GeoIP.SHA256 != "sha-ip" {
		t.Fatalf("geo: %+v", r.geo)
	}
	if r := buildRouting(1, nr, inbounds, aud, fakeGeo{nodeapi.GeoSite: []byte("site")}, false); r.geo == nil || r.geo.GeoIP != nil {
		t.Fatalf("geo without the panel's geoip base: %+v", r.geo)
	}
	var auds []int64
	for _, a := range r.audiences {
		auds = append(auds, a.rule)
	}
	if !slices.Equal(auds, []int64{13, 14}) {
		t.Fatalf("audiences: %v", auds)
	}
	// A node whose relay runs and takes its rules: those that name no inbound and no client and
	// decide by the connection take the traffic of other nodes too, and only with the relay.
	var transit []int64
	for _, rule := range buildRouting(1, nr, inbounds, aud, bases, true).rules {
		if rule.Transit {
			transit = append(transit, rule.ID)
		}
	}
	if !slices.Equal(transit, []int64{15, 16, 17, 19, 20}) || slices.ContainsFunc(r.rules, func(rule nodeapi.RoutingRule) bool { return rule.Transit }) {
		t.Fatalf("transit rules: %v", transit)
	}
	// The same routing, read again, is the same state: maps read in another order change nothing.
	for range 5 {
		if again := buildRouting(1, nr, inbounds, aud, bases, false); jsonOf(stateOf(again)) != jsonOf(stateOf(r)) {
			t.Fatal("the routing is built in another order")
		}
	}
	// Without the panel's base no hash is named: the node leaves the rule out.
	if r := buildRouting(1, nr, inbounds, aud, fakeGeo{}, false); r.geo != nil {
		t.Fatalf("geo without a base: %+v", r.geo)
	}
	if r := buildRouting(1, nr, inbounds, aud, nil, false); r.geo != nil {
		t.Fatalf("geo without the bases: %+v", r.geo)
	}
}

func stateOf(r nodeRouting) nodeapi.DesiredState {
	return nodeapi.DesiredState{RoutingRules: r.rules, ProxyGroups: r.groups, ExtOutbounds: r.exts, Geo: r.geo}
}

func jsonOf(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// A policy change that moves a client into a routing rule's audience changes whom the node's
// rules decide for, and so sends the state again.
func TestRoutedAudienceFollowsTheClients(t *testing.T) {
	s := &Syncer{routeAudiences: []routeAudience{{rule: 13, tariffs: []int64{7}}, {rule: 21, users: []int64{44}}}}
	before := &snapshot{users: []db.User{{ID: 43, TariffID: sql.NullInt64{Int64: 7, Valid: true}}}, owners: []db.ListSlotUsersRow{{UserID: 43, SlotName: "u43"}}}
	key := audienceKey(nil, s.routedAudience(before))
	if want := audienceKey(nil, []ruleSlots{{13, []string{"u43"}}}); key != want || key == 0 {
		t.Fatalf("key %x, want %x", key, want)
	}
	after := &snapshot{users: append(before.users, db.User{ID: 44}), owners: append(before.owners, db.ListSlotUsersRow{UserID: 44, SlotName: "u44"})}
	if audienceKey(nil, s.routedAudience(after)) == key {
		t.Fatal("a client that came into a rule's audience changed nothing")
	}
}

// geoNode is a node that takes geo bases, and fails to when told.
type geoNode struct {
	*fakeNode
	puts []string
	err  error
}

func (g *geoNode) PutGeo(_ context.Context, kind string, body io.Reader, a nodeapi.GeoAsset) error {
	raw, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	g.puts = append(g.puts, kind+":"+string(raw)+":"+a.SHA256)
	return g.err
}

// The panel sends a node the bases its rules need and it does not hold, only to a node that
// knows the routing, and again later and later while it fails.
func TestPushGeo(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	node := &geoNode{fakeNode: &fakeNode{}}
	m := &Manager{now: func() time.Time { return now }, geo: fakeGeo{nodeapi.GeoSite: []byte("site"), nodeapi.GeoIP: []byte("ip")}}
	s := &Syncer{m: m, node: node, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	health := func(r *nodeapi.RoutingStatus) {
		s.health.Store(&HealthView{OK: true, Health: nodeapi.Health{Routing: r}})
	}
	want := &nodeapi.GeoAssets{Geosite: &nodeapi.GeoAsset{SHA256: "sha-site"}, GeoIP: &nodeapi.GeoAsset{SHA256: "sha-ip"}}
	ctx := context.Background()

	health(nil) // a node before the routing
	s.pushGeo(ctx, want)
	if len(node.puts) != 0 {
		t.Fatalf("sent to an older node: %v", node.puts)
	}
	health(&nodeapi.RoutingStatus{Geo: map[string]string{nodeapi.GeoIP: "sha-ip"}})
	s.pushGeo(ctx, want)
	if !slices.Equal(node.puts, []string{"geosite:site:sha-site"}) {
		t.Fatalf("puts: %v", node.puts)
	}
	s.pushGeo(ctx, want) // the node's health has not caught up yet
	now = now.Add(geoSettle)
	health(&nodeapi.RoutingStatus{Geo: map[string]string{nodeapi.GeoSite: "sha-site", nodeapi.GeoIP: "sha-ip"}})
	s.pushGeo(ctx, want)
	if len(node.puts) != 1 {
		t.Fatalf("sent again: %v", node.puts)
	}

	node.puts, node.err = nil, errors.New("refused")
	health(&nodeapi.RoutingStatus{})
	for i, wait := range []time.Duration{0, geoRetry, 2 * geoRetry, 4 * geoRetry} {
		now = now.Add(wait)
		s.pushGeo(ctx, &nodeapi.GeoAssets{GeoIP: want.GeoIP})
		s.pushGeo(ctx, &nodeapi.GeoAssets{GeoIP: want.GeoIP}) // too soon
		if len(node.puts) != i+1 {
			t.Fatalf("after %d failures: %v", i, node.puts)
		}
	}
	if s.geoSent[nodeapi.GeoIP].fails != 4 {
		t.Fatalf("failures: %+v", s.geoSent)
	}
}

// An external proxy is tried from a node that has the call; one that has not is unavailable.
func TestManagerProbeExt(t *testing.T) {
	s, _, _, _, _ := setup(t)
	if _, err := s.m.ProbeExt(context.Background(), LocalNode, nodeapi.ExtOutbound{}); !errors.Is(err, nodeapi.ErrUnavailable) {
		t.Fatalf("a node without the call: %v", err)
	}
	s.node = &probeNode{fakeNode: &fakeNode{}}
	r, err := s.m.ProbeExt(context.Background(), LocalNode, nodeapi.ExtOutbound{Name: "EXT-1"})
	if err != nil || !r.OK || r.IP != "EXT-1" {
		t.Fatalf("%+v %v", r, err)
	}
}

type probeNode struct{ *fakeNode }

func (probeNode) ProbeExt(_ context.Context, e nodeapi.ExtOutbound) (nodeapi.ProbeResult, error) {
	return nodeapi.ProbeResult{OK: true, IP: e.Name}, nil
}
