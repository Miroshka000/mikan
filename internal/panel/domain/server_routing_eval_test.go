package domain

import (
	"database/sql"
	"net/netip"
	"reflect"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// routeCase is a connection of the route test and where it must leave.
type routeCase struct {
	name     string
	in       RouteTestInput
	stage    string
	outbound string
	rule     int64
	trace    []string
}

// The route test takes a connection through the node's stages in the node's order: its
// private networks, port 25 and the egress filters before any rule; then the rules of its
// profiles in order, each judged as the node renders it (left out off its inbounds or
// without clients, past when its geo base is not on the panel, turned around by invert);
// then the inbound's cascade, WARP and straight out.
func TestEvaluateRoute(t *testing.T) {
	k := newRoutingKit(t)
	const own = int64(1)
	b := k.node("B")
	tariffs, err := k.st.Q.ListTariffs(k.ctx)
	if err != nil || len(tariffs) < 3 {
		t.Fatalf("the seeded tariffs: %v", err)
	}
	u1, err := k.users.Create(k.ctx, CreateInput{Name: "u1", TariffID: tariffs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := k.users.Create(k.ctx, CreateInput{Name: "u2", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	ownIns, err := k.st.Q.ListNodeInbounds(k.ctx, own)
	if err != nil || len(ownIns) == 0 {
		t.Fatalf("the own node's inbounds: %v", err)
	}
	bIn, err := k.st.Q.CreateInbound(k.ctx, db.CreateInboundParams{NodeID: b.ID, Name: "b-in", Preset: "custom", Port: "8443", Config: "{}",
		CreatedAt: k.now.Unix(), UpdatedAt: k.now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	off := socksIn
	off.Enabled = false
	ext := k.outbound(off)
	p := k.profile("Main")
	rules := []RoutingRule{
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{TariffIDs: []int64{tariffs[2].ID}, DomainSuffixes: []string{"keep.example"}, Invert: true}, TargetKind: TargetReject}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{InboundIDs: []int64{bIn.ID}}, TargetKind: TargetReject}),
		k.rule(p.ID, RoutingRuleInput{Enabled: false, Match: RuleMatch{Geosites: []string{"youtube"}}, TargetKind: TargetWarp}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DomainSuffixes: []string{"example.org"}}, TargetKind: TargetExt, TargetID: ext.ID}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{TariffIDs: []int64{tariffs[0].ID}, DstPorts: []string{"8443"}}, TargetKind: TargetNode, TargetID: b.ID}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{IPCIDRs: []string{"198.51.100.0/24"}}, TargetKind: TargetNode, TargetID: own}),
		k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DstPorts: []string{"443", "80"}, Network: "tcp", Invert: true}, TargetKind: TargetReject}),
	}
	// The geosite rule is on: it was saved off, the panel having no base.
	k.exec("UPDATE routing_rules SET enabled = true WHERE id = $1", rules[2].ID)
	k.assign(own, NodeProfile{ProfileID: p.ID, Enabled: true})
	k.dns["app.example.net"] = []netip.Addr{netip.MustParseAddr("198.51.100.20")}
	cfg := filters.Default()
	cfg.Egress.Enabled, cfg.Egress.Mail = true, false
	cfg.Egress.Ports, cfg.Egress.Domains = []string{"6881"}, []string{"blocked.example"}
	cfg.Egress.Sites = []filters.SiteFilterOverride{{UserID: u2.ID, Domain: "ok.blocked.example", Allow: true}}
	if err := settings.Set(k.ctx, settings.New(k.st.Q), filters.KeyConfig, cfg); err != nil {
		t.Fatal(err)
	}
	head := []string{StepSkip, StepSkip, StepUnknownGeo}
	for _, c := range []routeCase{
		{"a private address before an inverted rule", RouteTestInput{Host: "10.0.0.1", Port: 5000, Network: "udp"}, StagePrivate, "REJECT", 0, nil},
		{"mail", RouteTestInput{Host: "mail.example.com", Port: 25, Network: "tcp"}, StageSMTP, "REJECT", 0, nil},
		{"a closed port before a rule", RouteTestInput{Host: "www.example.org", Port: 6881, Network: "tcp"}, StageEgress, "REJECT", 0, nil},
		{"a closed domain", RouteTestInput{Host: "x.blocked.example", Port: 443, Network: "tcp"}, StageEgress, "REJECT", 0, nil},
		{"a disabled proxy fails closed", RouteTestInput{Host: "www.example.org", Port: 443, Network: "tcp"}, StageRouting, "REJECT", rules[3].ID,
			append(head, StepMatch)},
		{"a tariff's rule", RouteTestInput{Host: "app.example.net", Port: 8443, Network: "tcp", UserID: u1.ID}, StageRouting, nodeapi.ExitName(b.ID), rules[4].ID,
			append(head, StepMiss, StepMatch)},
		{"the own node is straight out", RouteTestInput{Host: "app.example.net", Port: 8443, Network: "tcp", UserID: u2.ID}, StageRouting, "DIRECT", rules[5].ID,
			append(head, StepMiss, StepMiss, StepMatch)},
		{"invert", RouteTestInput{Host: "203.0.113.5", Port: 5000, Network: "udp"}, StageRouting, "REJECT", rules[6].ID,
			append(head, StepMiss, StepMiss, StepMiss, StepMatch)},
		{"an override past a closed domain", RouteTestInput{Host: "ok.blocked.example", Port: 443, Network: "tcp", UserID: u2.ID}, StageDefault, "DIRECT", 0,
			append(head, StepMiss, StepMiss, StepMiss, StepMiss)},
		{"straight out", RouteTestInput{Host: "203.0.113.5", Port: 443, Network: "tcp"}, StageDefault, "DIRECT", 0,
			append(head, StepMiss, StepMiss, StepMiss, StepMiss)},
	} {
		got, err := k.r.EvaluateRoute(k.ctx, own, c.in, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		checkRoute(t, c, got)
	}
	got, err := k.r.EvaluateRoute(k.ctx, own, RouteTestInput{Host: "app.example.net", Port: 8443, Network: "tcp", UserID: u2.ID}, nil)
	if err != nil || !reflect.DeepEqual(got.Resolved, []string{"198.51.100.20"}) || got.Target != (RouteTarget{Kind: TargetNode, ID: own, Name: k.nodeName(own)}) {
		t.Fatalf("resolved %v, target %+v: %v", got.Resolved, got.Target, err)
	}
}

// After the rules: the inbound's cascade, failing closed while its node is off, then WARP by
// the inbound or WARP's routes.
func TestEvaluateRouteAfterTheRules(t *testing.T) {
	k := newRoutingKit(t)
	const own = int64(1)
	b := k.node("B")
	ins, err := k.st.Q.ListNodeInbounds(k.ctx, own)
	if err != nil || len(ins) < 2 {
		t.Fatalf("the own node's inbounds: %v", err)
	}
	if err := k.st.Q.SetInboundExit(k.ctx, db.SetInboundExitParams{ExitNodeID: sql.NullInt64{Int64: b.ID, Valid: true}, Outbound: "direct", ID: ins[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := k.st.Q.SetInboundOutbound(k.ctx, db.SetInboundOutboundParams{Outbound: "warp", ID: ins[1].ID}); err != nil {
		t.Fatal(err)
	}
	if err := k.st.Q.SaveNodeWarp(k.ctx, db.SaveNodeWarpParams{NodeID: own, Source: "import", Routes: `["warp.example","192.0.2.0/24"]`,
		CreatedAt: k.now.Unix(), UpdatedAt: k.now.Unix()}); err != nil {
		t.Fatal(err)
	}
	k.dns["svc.example.net"] = []netip.Addr{netip.MustParseAddr("192.0.2.10")}
	for _, c := range []routeCase{
		{"the inbound's exit", RouteTestInput{Host: "203.0.113.5", Port: 443, Network: "tcp", InboundID: ins[0].ID}, StageExit, nodeapi.ExitName(b.ID), 0, []string{}},
		{"the inbound to WARP", RouteTestInput{Host: "203.0.113.5", Port: 443, Network: "tcp", InboundID: ins[1].ID}, StageWarp, "WARP", 0, []string{}},
		{"WARP's domain", RouteTestInput{Host: "a.warp.example", Port: 443, Network: "tcp"}, StageWarp, "WARP", 0, []string{}},
		{"WARP's network for a name", RouteTestInput{Host: "svc.example.net", Port: 443, Network: "tcp"}, StageWarp, "WARP", 0, []string{}},
		{"none", RouteTestInput{Host: "203.0.113.5", Port: 443, Network: "tcp"}, StageDefault, "DIRECT", 0, []string{}},
	} {
		got, err := k.r.EvaluateRoute(k.ctx, own, c.in, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		checkRoute(t, c, got)
	}
	// The exit off: the node gets an exit it cannot reach, and the inbound's traffic fails there.
	k.exec("UPDATE nodes SET enabled = 0 WHERE id = $1", b.ID)
	got, err := k.r.EvaluateRoute(k.ctx, own, RouteTestInput{Host: "203.0.113.5", Port: 443, Network: "tcp", InboundID: ins[0].ID}, nil)
	if err != nil || got.Stage != StageExit || got.Outbound != nodeapi.RouteReject || got.Target != (RouteTarget{Kind: TargetNode, ID: b.ID, Name: "B"}) {
		t.Fatalf("the exit off: %+v %v", got, err)
	}
	_, err = k.r.EvaluateRoute(k.ctx, own, RouteTestInput{Host: "bad host", Port: 443, Network: "tcp"}, nil)
	wantRoutingErr(t, err, "host", codeTestHost, "bad host")
	bIn, err := k.st.Q.CreateInbound(k.ctx, db.CreateInboundParams{NodeID: b.ID, Name: "b-in", Preset: "custom", Port: "8443", Config: "{}",
		CreatedAt: k.now.Unix(), UpdatedAt: k.now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = k.r.EvaluateRoute(k.ctx, own, RouteTestInput{Host: "a.example", Port: 443, Network: "tcp", InboundID: bIn.ID}, nil)
	wantRoutingErr(t, err, "inbound_id", codeMatchInbound, bIn.ID)
	_, err = k.r.EvaluateRoute(k.ctx, own, RouteTestInput{Host: "a.example", Port: 443, Network: "tcp", UserID: 9999}, nil)
	wantRoutingErr(t, err, "user_id", codeMatchUser, int64(9999))
}

// A geosite rule is matched by the panel's base once it is there.
func TestEvaluateRouteGeo(t *testing.T) {
	k := newRoutingKit(t)
	k.geo.sites = map[string][]string{"youtube": {"www.youtube.com"}}
	k.geo.ips = map[string][]netip.Prefix{"nl": {netip.MustParsePrefix("198.51.100.0/24")}}
	p := k.profile("Geo")
	site := k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{Geosites: []string{"youtube"}}, TargetKind: TargetWarp})
	ip := k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{GeoIPs: []string{"nl"}}, TargetKind: TargetDirect})
	k.assign(1, NodeProfile{ProfileID: p.ID, Enabled: true})
	got, err := k.r.EvaluateRoute(k.ctx, 1, RouteTestInput{Host: "www.youtube.com", Port: 443, Network: "tcp"}, nil)
	// The node has no WARP: the rule fails closed.
	if err != nil || got.RuleID != site.ID || got.Outbound != "REJECT" || got.Target.Kind != TargetWarp {
		t.Fatalf("geosite: %+v %v", got, err)
	}
	got, err = k.r.EvaluateRoute(k.ctx, 1, RouteTestInput{Host: "198.51.100.7", Port: 443, Network: "tcp"}, nil)
	if err != nil || got.RuleID != ip.ID || got.Outbound != "DIRECT" {
		t.Fatalf("geoip: %+v %v", got, err)
	}
}

func checkRoute(t *testing.T, c routeCase, got RouteTestResult) {
	t.Helper()
	steps := []string{}
	for _, s := range got.Trace {
		steps = append(steps, s.Result)
	}
	if c.trace == nil {
		c.trace = []string{}
	}
	if got.Stage != c.stage || got.Outbound != c.outbound || got.RuleID != c.rule || !reflect.DeepEqual(steps, c.trace) {
		t.Errorf("%s: %s %s rule %d %v, want %s %s rule %d %v", c.name, got.Stage, got.Outbound, got.RuleID, steps, c.stage, c.outbound, c.rule, c.trace)
	}
}

func (k *routingKit) nodeName(id int64) string {
	k.t.Helper()
	n, err := k.st.Q.GetNode(k.ctx, id)
	if err != nil {
		k.t.Fatal(err)
	}
	return n.Name
}

// An inverted rule turns its traffic around, not its clients: for its own clients every other
// site, for anyone else nothing, as the node renders it.
func TestEvaluateRouteInvertKeepsItsClients(t *testing.T) {
	k := newRoutingKit(t)
	const own = int64(1)
	tariffs, err := k.st.Q.ListTariffs(k.ctx)
	if err != nil || len(tariffs) < 2 {
		t.Fatalf("the seeded tariffs: %v", err)
	}
	u1, err := k.users.Create(k.ctx, CreateInput{Name: "u1", TariffID: tariffs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := k.users.Create(k.ctx, CreateInput{Name: "u2", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	p := k.profile("Main")
	rule := k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{TariffIDs: []int64{tariffs[0].ID}, DomainSuffixes: []string{"keep.example"}, Invert: true},
		TargetKind: TargetReject})
	k.assign(own, NodeProfile{ProfileID: p.ID, Enabled: true})
	for _, c := range []routeCase{
		{"its client, another site", RouteTestInput{Host: "else.example", Port: 443, Network: "tcp", UserID: u1.ID}, StageRouting, "REJECT", rule.ID, []string{StepMatch}},
		{"its client, its site", RouteTestInput{Host: "a.keep.example", Port: 443, Network: "tcp", UserID: u1.ID}, StageDefault, "DIRECT", 0, []string{StepMiss}},
		{"another client", RouteTestInput{Host: "else.example", Port: 443, Network: "tcp", UserID: u2.ID}, StageDefault, "DIRECT", 0, []string{StepMiss}},
	} {
		got, err := k.r.EvaluateRoute(k.ctx, own, c.in, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		checkRoute(t, c, got)
	}
}
