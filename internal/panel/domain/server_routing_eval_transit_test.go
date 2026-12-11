package domain

import (
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// transitConn is a connection another node passes through the tested node's relay.
func transitConn(host string, port int, network string) RouteTestInput {
	return RouteTestInput{Host: host, Port: port, Network: network, Transit: true}
}

// route is the route test of in at node id, with outdated the API's word on the node's release.
func (k *routingKit) route(id int64, outdated TransitLookup, in RouteTestInput) RouteTestResult {
	k.t.Helper()
	got, err := k.r.EvaluateRoute(k.ctx, id, in, outdated)
	if err != nil {
		k.t.Fatalf("%+v: %v", in, err)
	}
	return got
}

// routes runs each case at node id, as checkRoute checks it.
func (k *routingKit) routes(id int64, cases ...routeCase) {
	k.t.Helper()
	for _, c := range cases {
		checkRoute(k.t, c, k.route(id, nil, c.in))
	}
}

// setRelayOut sends what no rule takes of node id's relay out by outbound: "direct" or "warp".
func (k *routingKit) setRelayOut(id int64, outbound string) {
	k.t.Helper()
	if err := k.st.Q.SetNodeRelayRoute(k.ctx, db.SetNodeRelayRouteParams{Outbound: outbound, NodeID: id}); err != nil {
		k.t.Fatal(err)
	}
}

// Transit is the traffic other nodes pass through a node's relay. Of the rules the node runs only
// those that name no inbound and no client and decide by the connection take it, inverted or not;
// the trace marks every other one as its own clients' alone, the rule of no condition too, and a
// rule the node does not run as not on it. While the relay does not take the rules, or the node
// runs a release that does not know them, no rule is looked at. What no rule takes goes by the
// relay's route.
func TestEvaluateRouteTransitRules(t *testing.T) {
	k := newRoutingKit(t)
	b, c := k.node("B"), k.node("C")
	k.relay(b)
	tariffs, err := k.st.Q.ListTariffs(k.ctx)
	if err != nil || len(tariffs) == 0 {
		t.Fatalf("the seeded tariffs: %v", err)
	}
	if _, err := k.users.Create(k.ctx, CreateInput{Name: "u1", TariffID: tariffs[0].ID}); err != nil {
		t.Fatal(err)
	}
	ins := map[int64]db.Inbound{}
	for _, n := range []db.Node{b, c} {
		in, err := k.st.Q.CreateInbound(k.ctx, db.CreateInboundParams{NodeID: n.ID, Name: n.Name + "-in", Preset: "custom", Port: "8443", Config: "{}",
			CreatedAt: k.now.Unix(), UpdatedAt: k.now.Unix()})
		if err != nil {
			t.Fatal(err)
		}
		ins[n.ID] = in
	}
	youtube := []string{"youtube.com"}
	p := k.profile("Transit")
	rules := []RoutingRule{
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{InboundIDs: []int64{ins[c.ID].ID}, DomainSuffixes: youtube}, TargetKind: TargetReject}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{TariffIDs: []int64{tariffs[0].ID}, DomainSuffixes: youtube}, TargetKind: TargetReject}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{InboundIDs: []int64{ins[b.ID].ID}, DomainSuffixes: youtube}, TargetKind: TargetReject}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DomainSuffixes: youtube}, TargetKind: TargetNode, TargetID: c.ID}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DstPorts: []string{"443", "80"}, Network: "tcp", Invert: true}, TargetKind: TargetReject}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetReject}),
	}
	k.assign(b.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
	nt := StepNotTransit
	k.routes(b.ID,
		routeCase{"a transit rule", transitConn("www.youtube.com", 443, "tcp"), StageRouting, nodeapi.ExitName(c.ID), rules[3].ID, []string{StepSkip, nt, nt, StepMatch}},
		routeCase{"an inverted one", transitConn("203.0.113.5", 5000, "udp"), StageRouting, "REJECT", rules[4].ID, []string{StepSkip, nt, nt, StepMiss, StepMatch}},
		routeCase{"none: the relay's route", transitConn("203.0.113.5", 443, "tcp"), StageDefault, "DIRECT", 0, []string{StepSkip, nt, nt, StepMiss, StepMiss, nt}},
		// A client of the node meets the rule of no condition.
		routeCase{"a client", RouteTestInput{Host: "203.0.113.5", Port: 443, Network: "tcp"}, StageRouting, "REJECT", rules[5].ID,
			[]string{StepSkip, StepMiss, StepMiss, StepMiss, StepMiss, StepMatch}},
	)
	if got := k.route(b.ID, nil, transitConn("www.youtube.com", 443, "tcp")); !got.RelayRules || got.RulesOutdated {
		t.Fatalf("the relay takes the rules: %+v", got)
	}
	if got := k.route(b.ID, nil, RouteTestInput{Host: "www.youtube.com", Port: 443, Network: "tcp"}); got.RelayRules || got.RulesOutdated {
		t.Fatalf("a client's test says nothing of the relay: %+v", got)
	}
	if err := k.setRules(b.ID, false); err != nil {
		t.Fatal(err)
	}
	k.routes(b.ID, routeCase{"the relay off the rules", transitConn("www.youtube.com", 443, "tcp"), StageDefault, "DIRECT", 0, nil})
	if got := k.route(b.ID, nil, transitConn("www.youtube.com", 443, "tcp")); got.RelayRules || got.RulesOutdated {
		t.Fatalf("the relay off the rules: %+v", got)
	}
	if err := k.setRules(b.ID, true); err != nil {
		t.Fatal(err)
	}
	old := func(n db.Node) bool { return n.ID == b.ID }
	got := k.route(b.ID, old, transitConn("www.youtube.com", 443, "tcp"))
	if got.Stage != StageDefault || got.Outbound != "DIRECT" || len(got.Trace) != 0 || !got.RelayRules || !got.RulesOutdated {
		t.Fatalf("a node older than the transit rules: %+v", got)
	}
	// Its own clients keep the rules.
	if got := k.route(b.ID, old, RouteTestInput{Host: "203.0.113.5", Port: 443, Network: "tcp"}); got.RuleID != rules[5].ID || got.RulesOutdated {
		t.Fatalf("a client of an old node: %+v", got)
	}
}

// What no rule takes leaves by the relay's route, after the rules as the node orders them: on
// through another node, ahead of WARP's own routes, and failing closed while that node is off;
// to the node's WARP, and straight out on a node without it, as an inbound set to WARP does;
// straight out past WARP's own routes.
func TestEvaluateRouteTransitRelayRoute(t *testing.T) {
	k := newRoutingKit(t)
	b, c := k.node("B"), k.node("C")
	k.relay(b)
	if err := k.routeRelay(b.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := k.st.Q.SaveNodeWarp(k.ctx, db.SaveNodeWarpParams{NodeID: b.ID, Source: "import", Routes: `["warp.example"]`,
		CreatedAt: k.now.Unix(), UpdatedAt: k.now.Unix()}); err != nil {
		t.Fatal(err)
	}
	p := k.profile("Transit")
	rule := k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DomainSuffixes: []string{"rule.example"}}, TargetKind: TargetDirect})
	k.assign(b.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
	miss := []string{StepMiss}
	k.routes(b.ID,
		routeCase{"a rule ahead of the route", transitConn("a.rule.example", 443, "tcp"), StageRouting, "DIRECT", rule.ID, []string{StepMatch}},
		routeCase{"on through a node", transitConn("a.warp.example", 443, "tcp"), StageRelay, nodeapi.ExitName(c.ID), 0, miss},
	)
	if got := k.route(b.ID, nil, transitConn("a.warp.example", 443, "tcp")); got.Target != (RouteTarget{Kind: TargetNode, ID: c.ID, Name: "C"}) {
		t.Fatalf("the next node: %+v", got.Target)
	}
	// The next node off: B gets an exit it cannot reach, and the traffic fails there.
	k.exec("UPDATE nodes SET enabled = 0 WHERE id = $1", c.ID)
	k.routes(b.ID, routeCase{"the next node off", transitConn("a.warp.example", 443, "tcp"), StageRelay, "REJECT", 0, miss})
	if got := k.route(b.ID, nil, transitConn("a.warp.example", 443, "tcp")); got.Target != (RouteTarget{Kind: TargetNode, ID: c.ID, Name: "C"}) {
		t.Fatalf("the next node off: %+v", got.Target)
	}
	k.setRelayOut(b.ID, "warp")
	k.routes(b.ID, routeCase{"to WARP", transitConn("203.0.113.5", 443, "tcp"), StageRelay, "WARP", 0, miss})
	k.setRelayOut(b.ID, "direct")
	k.routes(b.ID,
		routeCase{"WARP's domain", transitConn("a.warp.example", 443, "tcp"), StageWarp, "WARP", 0, miss},
		routeCase{"straight out", transitConn("203.0.113.5", 443, "tcp"), StageDefault, "DIRECT", 0, miss},
	)
	k.exec("UPDATE node_warp SET enabled = 0 WHERE node_id = $1", b.ID)
	k.setRelayOut(b.ID, "warp")
	k.routes(b.ID, routeCase{"to WARP the node has not", transitConn("a.warp.example", 443, "tcp"), StageDefault, "DIRECT", 0, miss})
}

// Ahead of the rules the relay meets the node's REJECT rules that hold for everyone: its private
// networks, port 25 and the egress filters closed for everyone. The filters of some clients are
// the entry node's to apply, and a domain closed for everyone that a client with a slot may reach
// is open to the relay: the node trusts the entry's decision.
func TestEvaluateRouteTransitEgress(t *testing.T) {
	k := newRoutingKit(t)
	b := k.node("B")
	k.relay(b)
	tariffs, err := k.st.Q.ListTariffs(k.ctx)
	if err != nil || len(tariffs) == 0 {
		t.Fatalf("the seeded tariffs: %v", err)
	}
	u1, err := k.users.Create(k.ctx, CreateInput{Name: "u1", TariffID: tariffs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := k.users.Create(k.ctx, CreateInput{Name: "u2", TariffID: tariffs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	k.exec("UPDATE users SET slot_id = NULL WHERE id = $1", u2.ID)
	cfg := filters.Default()
	cfg.Egress.Enabled, cfg.Egress.Mail = true, false
	cfg.Egress.Ports, cfg.Egress.Domains = []string{"6881"}, []string{"blocked.example"}
	cfg.Egress.Rules = []filters.AudienceRule{{Kind: "domain", Value: "scoped.example", Scope: "except", Users: []int64{u1.ID}}}
	cfg.Egress.Sites = []filters.SiteFilterOverride{
		{UserID: u1.ID, Domain: "deny.example"},
		{UserID: u1.ID, Domain: "ok.blocked.example", Allow: true},
		{UserID: u2.ID, Domain: "gone.blocked.example", Allow: true},
	}
	if err := settings.Set(k.ctx, settings.New(k.st.Q), filters.KeyConfig, cfg); err != nil {
		t.Fatal(err)
	}
	k.routes(b.ID,
		routeCase{"a private address", transitConn("10.0.0.1", 443, "tcp"), StagePrivate, "REJECT", 0, nil},
		routeCase{"mail", transitConn("mail.example.com", 25, "tcp"), StageSMTP, "REJECT", 0, nil},
		routeCase{"a port closed for everyone", transitConn("203.0.113.5", 6881, "udp"), StageEgress, "REJECT", 0, nil},
		routeCase{"a domain closed for everyone", transitConn("x.blocked.example", 443, "tcp"), StageEgress, "REJECT", 0, nil},
		routeCase{"a client's allowed name", transitConn("a.ok.blocked.example", 443, "tcp"), StageDefault, "DIRECT", 0, nil},
		routeCase{"one of a client with no slot", transitConn("gone.blocked.example", 443, "tcp"), StageEgress, "REJECT", 0, nil},
		routeCase{"the clients' filter", transitConn("scoped.example", 443, "tcp"), StageDefault, "DIRECT", 0, nil},
		routeCase{"a client's own block", transitConn("deny.example", 443, "tcp"), StageDefault, "DIRECT", 0, nil},
		// The node's own clients meet those, and only their own allowed names.
		routeCase{"a client and the clients' filter", RouteTestInput{Host: "scoped.example", Port: 443, Network: "tcp"}, StageEgress, "REJECT", 0, nil},
		routeCase{"a client and another's allowed name", RouteTestInput{Host: "ok.blocked.example", Port: 443, Network: "tcp"}, StageEgress, "REJECT", 0, nil},
	)
}

// A test of transit names no inbound and no client, the relay having neither, and needs the
// node's relay: without one no node passes through it.
func TestEvaluateRouteTransitRefused(t *testing.T) {
	k := newRoutingKit(t)
	b := k.node("B")
	in := transitConn("a.example", 443, "tcp")
	in.UserID = 1
	_, err := k.r.EvaluateRoute(k.ctx, b.ID, in, nil)
	wantRoutingErr(t, err, "transit", codeTestTransit, nil)
	in.UserID, in.InboundID = 0, 1
	_, err = k.r.EvaluateRoute(k.ctx, b.ID, in, nil)
	wantRoutingErr(t, err, "transit", codeTestTransit, nil)
	_, err = k.r.EvaluateRoute(k.ctx, b.ID, transitConn("a.example", 443, "tcp"), nil)
	wantRoutingErr(t, err, "transit", codeTestNoRelay, nil)
	k.relay(b)
	if got := k.route(b.ID, nil, transitConn("a.example", 443, "tcp")); got.Stage != StageDefault {
		t.Fatalf("a node with its relay: %+v", got)
	}
}
