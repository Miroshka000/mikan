package nodesync

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// panelGeo is the panel's geo bases as the routing's checks see them: a geosite base with
// google in it, no geoip base.
type panelGeo struct{}

func (panelGeo) Loaded(kind string) bool               { return kind == nodeapi.GeoSite }
func (panelGeo) Known(kind, name string) bool          { return kind == nodeapi.GeoSite && name == "google" }
func (panelGeo) MatchSite(string, string) bool         { return false }
func (panelGeo) MatchIP(string, netip.Addr) bool       { return false }
func (panelGeo) Asset(string) (nodeapi.GeoAsset, bool) { return nodeapi.GeoAsset{}, false }

// routingOn is the server's routing on st, every name leading to a public address.
func routingOn(st *store.Store, now *time.Time) *domain.Routing {
	return &domain.Routing{Store: st, Geo: panelGeo{}, Now: func() time.Time { return *now },
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.50")}, nil
		}}
}

// noErr fails the test on err.
func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A node's state from its profiles: the enabled rules in order, resolved for it, the groups
// and external proxies they reach, its own node as DIRECT, the exit to the node a rule names
// (whose relay runs for it), the geo base, the same state twice; and a client who comes into a
// rule's tariff reaches the node with the policy change.
func TestRoutingStateFromProfiles(t *testing.T) {
	a, node, st, users, now := setup(t)
	ctx := context.Background()
	q := st.Q
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, time.Now())
	nb, _, err := domain.AddNode(ctx, st, panel, domain.NodeInput{Name: "B", Host: "198.51.100.20", APIPort: 40000}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b := a.m.attach(t, nb.ID, Target{Node: &fakeNode{}, TLS: fakeTLS})
	a.m.SetGeo(fakeGeo{nodeapi.GeoSite: []byte("site")})
	r := routingOn(st, now)
	ext, err := r.CreateOutbound(ctx, domain.EgressOutboundInput{Name: "EU", Type: nodeapi.ExtSOCKS5, Server: "proxy.example.com", Port: 1080, Enabled: true})
	noErr(t, err)
	off, err := r.CreateOutbound(ctx, domain.EgressOutboundInput{Name: "Off", Type: nodeapi.ExtSOCKS5, Server: "off.example.com", Port: 1080})
	noErr(t, err)
	grp, err := r.CreateGroup(ctx, domain.EgressGroupInput{Name: "auto", Strategy: nodeapi.GroupFallback, Enabled: true,
		Members: []string{fmt.Sprint("ext:", ext.ID), fmt.Sprint("node:", nb.ID), fmt.Sprint("node:", a.id), "direct"}})
	noErr(t, err)
	tariffs, err := q.ListTariffs(ctx)
	noErr(t, err)
	client, err := users.Create(ctx, domain.CreateInput{Name: "client", TariffID: tariffs[1].ID})
	noErr(t, err)
	ins, err := q.ListNodeInbounds(ctx, a.id)
	noErr(t, err)
	p, err := r.CreateProfile(ctx, domain.RoutingProfileInput{Name: "main"})
	noErr(t, err)
	rule := func(in domain.RoutingRuleInput) domain.RoutingRule {
		t.Helper()
		rr, err := r.CreateRule(ctx, p.ID, in)
		noErr(t, err)
		return rr
	}
	r1 := rule(domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{DomainSuffixes: []string{"a.example"}, InboundIDs: []int64{ins[0].ID}},
		TargetKind: domain.TargetGroup, TargetID: grp.ID})
	r2 := rule(domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{DstPorts: []string{"22"}}, TargetKind: domain.TargetNode, TargetID: nb.ID})
	rule(domain.RoutingRuleInput{Enabled: false, Match: domain.RuleMatch{DstPorts: []string{"23"}}, TargetKind: domain.TargetReject})
	r4 := rule(domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{DomainSuffixes: []string{"off.example"}}, TargetKind: domain.TargetExt, TargetID: off.ID})
	r5 := rule(domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{DomainSuffixes: []string{"t.example"}, TariffIDs: []int64{tariffs[2].ID}},
		TargetKind: domain.TargetNode, TargetID: a.id})
	r6 := rule(domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{Geosites: []string{"google"}}, TargetKind: domain.TargetReject})
	_, err = r.SetNodeProfiles(ctx, a.id, []domain.NodeProfile{{ProfileID: p.ID, Enabled: true}})
	noErr(t, err)

	da, err := a.desired(ctx)
	noErr(t, err)
	type view struct {
		ID       int64
		Target   string
		Inbounds []string
	}
	var got []view
	for _, rr := range da.RoutingRules {
		got = append(got, view{rr.ID, rr.Target, rr.Inbounds})
	}
	want := []view{{r1.ID, nodeapi.GroupName(grp.ID), []string{ins[0].Name}}, {r2.ID, nodeapi.ExitName(nb.ID), nil},
		{r4.ID, nodeapi.ExtName(off.ID), nil}, {r6.ID, nodeapi.RouteReject, nil}}
	if jsonOf(got) != jsonOf(want) {
		t.Fatalf("rules:\n%s\nwant:\n%s", jsonOf(got), jsonOf(want))
	}
	if len(da.ProxyGroups) != 1 || !slices.Equal(da.ProxyGroups[0].Members, []string{nodeapi.ExtName(ext.ID), nodeapi.ExitName(nb.ID), nodeapi.RouteDirect}) {
		t.Fatalf("groups: %+v", da.ProxyGroups)
	}
	if len(da.ExtOutbounds) != 1 || da.ExtOutbounds[0].Name != nodeapi.ExtName(ext.ID) || da.ExtOutbounds[0].Server != "proxy.example.com" {
		t.Fatalf("external proxies: %+v", da.ExtOutbounds)
	}
	if !slices.ContainsFunc(da.Exits, func(e nodeapi.Exit) bool { return e.Name == nodeapi.ExitName(nb.ID) && len(e.Inbounds) == 0 }) {
		t.Fatalf("exits: %+v", da.Exits)
	}
	if da.Geo == nil || da.Geo.Geosite == nil || da.Geo.Geosite.SHA256 != "sha-site" || da.Geo.GeoIP != nil {
		t.Fatalf("geo: %+v", da.Geo)
	}
	dbState, err := b.desired(ctx)
	noErr(t, err)
	if dbState.Relay == nil || !slices.ContainsFunc(dbState.Relay.Users, func(u nodeapi.Slot) bool { return u.Name == domain.RelayUserName(a.id) }) {
		t.Fatalf("B's relay does not run for A: %+v", dbState.Relay)
	}
	if again, err := a.desired(ctx); err != nil || stateKey(again) != stateKey(da) {
		t.Fatal("the same routing gave another state")
	}

	a.applyState(ctx)
	if len(node.applied) != 1 {
		t.Fatalf("states: %d", len(node.applied))
	}
	if _, err := users.Update(ctx, client.ID, domain.Patch{TariffID: &tariffs[2].ID}); err != nil {
		t.Fatal(err)
	}
	a.applyPolicyChange(ctx)
	if len(node.applied) != 2 {
		t.Fatalf("the client who came into the rule's tariff did not reach the node: %d states", len(node.applied))
	}
	i := slices.IndexFunc(node.applied[1].RoutingRules, func(rr nodeapi.RoutingRule) bool { return rr.ID == r5.ID })
	if i < 0 || node.applied[1].RoutingRules[i].Target != nodeapi.RouteDirect || len(node.applied[1].RoutingRules[i].Slots) == 0 {
		t.Fatalf("the tariff's rule: %+v", node.applied[1].RoutingRules)
	}

	// B's relay runs for A and, made new, takes B's rules: of B's rules those that decide by the
	// connection alone take A's traffic too; with the switch off none does. A's rules take no
	// other node's traffic: no node leaves through A.
	if slices.ContainsFunc(da.RoutingRules, func(rr nodeapi.RoutingRule) bool { return rr.Transit }) {
		t.Fatalf("A runs no relay: %+v", da.RoutingRules)
	}
	pb, err := r.CreateProfile(ctx, domain.RoutingProfileInput{Name: "B's"})
	noErr(t, err)
	onB := func(in domain.RoutingRuleInput) int64 {
		t.Helper()
		rr, err := r.CreateRule(ctx, pb.ID, in)
		noErr(t, err)
		return rr.ID
	}
	ru := onB(domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{DomainSuffixes: []string{"ru.example"}}, TargetKind: domain.TargetDirect})
	onB(domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{DomainSuffixes: []string{"t.example"}, TariffIDs: []int64{tariffs[2].ID}}, TargetKind: domain.TargetReject})
	onB(domain.RoutingRuleInput{Enabled: true, TargetKind: domain.TargetWarp})
	_, err = r.SetNodeProfiles(ctx, nb.ID, []domain.NodeProfile{{ProfileID: pb.ID, Enabled: true}})
	noErr(t, err)
	transitOfB := func() []int64 {
		t.Helper()
		state, err := b.desired(ctx)
		noErr(t, err)
		if len(state.RoutingRules) != 3 {
			t.Fatalf("B's rules: %+v", state.RoutingRules)
		}
		var out []int64
		for _, rr := range state.RoutingRules {
			if rr.Transit {
				out = append(out, rr.ID)
			}
		}
		return out
	}
	if got := transitOfB(); !slices.Equal(got, []int64{ru}) {
		t.Fatalf("B's rules for other nodes' traffic: %v, want %d", got, ru)
	}
	noErr(t, st.Tx(ctx, func(q *db.Queries) error { return domain.SetRelayRules(ctx, q, nb.ID, false) }))
	if got := transitOfB(); len(got) != 0 {
		t.Fatalf("B's relay does not take its rules, yet %v do", got)
	}
}

// putOrder is a node that notes how many states it had taken when a geo base came.
type putOrder struct {
	*fakeNode
	putAt []int
}

func (p *putOrder) PutGeo(_ context.Context, kind string, _ io.Reader, a nodeapi.GeoAsset) error {
	p.putAt = append(p.putAt, len(p.applied))
	return nil
}

// The geo base a node's rules need goes before the state that names it, to a node that knows
// the routing.
func TestGeoBaseGoesBeforeTheState(t *testing.T) {
	a, _, st, _, now := setup(t)
	ctx := context.Background()
	node := &putOrder{fakeNode: &fakeNode{}}
	a.node = node
	a.health.Store(&HealthView{OK: true, Health: nodeapi.Health{Routing: &nodeapi.RoutingStatus{}}})
	a.m.SetGeo(fakeGeo{nodeapi.GeoSite: []byte("site")})
	r := routingOn(st, now)
	p, err := r.CreateProfile(ctx, domain.RoutingProfileInput{Name: "main"})
	noErr(t, err)
	_, err = r.CreateRule(ctx, p.ID, domain.RoutingRuleInput{Enabled: true, Match: domain.RuleMatch{Geosites: []string{"google"}}, TargetKind: domain.TargetReject})
	noErr(t, err)
	_, err = r.SetNodeProfiles(ctx, a.id, []domain.NodeProfile{{ProfileID: p.ID, Enabled: true}})
	noErr(t, err)
	a.applyState(ctx)
	if !slices.Equal(node.putAt, []int{0}) || len(node.applied) != 1 || node.applied[0].Geo.Geosite.SHA256 != "sha-site" {
		t.Fatalf("puts before states %v, states %d", node.putAt, len(node.applied))
	}
}
