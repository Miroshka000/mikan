package domain

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"mikan/internal/panel/store/db"
)

// A rule takes the traffic other nodes relay through its node when it names no inbound and no
// client and decides by the connection itself; a rule of no condition does not, so what no rule
// takes goes by the relay's route.
func TestTransitRule(t *testing.T) {
	dest := []string{"example.ru"}
	for _, c := range []struct {
		name string
		m    RuleMatch
		want bool
	}{
		{"no condition", RuleMatch{}, false},
		{"exact names", RuleMatch{Domains: dest}, true},
		{"domains", RuleMatch{DomainSuffixes: dest}, true},
		{"keywords", RuleMatch{DomainKeywords: []string{"ru"}}, true},
		{"geosite", RuleMatch{Geosites: []string{"category-ru"}}, true},
		{"networks", RuleMatch{IPCIDRs: []string{"203.0.113.0/24"}}, true},
		{"geoip", RuleMatch{GeoIPs: []string{"ru"}}, true},
		{"ports", RuleMatch{DstPorts: []string{"443"}}, true},
		{"the network", RuleMatch{Network: "udp"}, true},
		{"inverted", RuleMatch{DstPorts: []string{"53"}, Invert: true}, true},
		{"inbounds", RuleMatch{DomainSuffixes: dest, InboundIDs: []int64{1}}, false},
		{"clients", RuleMatch{DomainSuffixes: dest, UserIDs: []int64{1}}, false},
		{"server groups", RuleMatch{DomainSuffixes: dest, GroupIDs: []int64{1}}, false},
		{"tariffs", RuleMatch{DomainSuffixes: dest, TariffIDs: []int64{1}}, false},
		{"inbounds alone", RuleMatch{InboundIDs: []int64{1}}, false},
		{"inverted with nothing to turn", RuleMatch{Invert: true}, false},
	} {
		if got := TransitRule(c.m); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// graphOf is the transit graph of edges, each from → to, in order.
func graphOf(edges ...[2]int64) *transitGraph {
	g := newTransitGraph()
	for _, e := range edges {
		g.add(e[0], e[1])
	}
	return g
}

// line is a chain of hops edges from node first: first → first+1 → … .
func line(first int64, hops int) [][2]int64 {
	out := make([][2]int64, hops)
	for i := range out {
		out[i] = [2]int64{first + int64(i), first + int64(i) + 1}
	}
	return out
}

// joined is the edges of parts, one part after the other.
func joined(parts ...[][2]int64) [][2]int64 {
	var out [][2]int64
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// Traffic of node 1's relay going on to node 2: a loop is any way back to a node on the way,
// node 1 included, met before any length; a node reached twice without a loop is no loop; the
// longest way decides the length, with the bound of a relay's way on (node 2 and maxChain-2
// more: node 1's traffic came a hop before it).
func TestTransitChain(t *testing.T) {
	back := [][2]int64{{2, 40}, {40, 1}}
	for _, c := range []struct {
		name  string
		edges [][2]int64
		want  error
	}{
		{"a chain of relays", joined([][2]int64{{1, 2}}, line(2, 3)), nil},
		{"a rule back to the node it came from", [][2]int64{{1, 2}, {2, 3}, {3, 1}}, ErrExitCycle},
		{"a diamond", [][2]int64{{2, 3}, {2, 4}, {3, 5}, {4, 5}, {5, 6}}, nil},
		{"the longest chain a cascade takes", line(2, maxChain-2), nil},
		{"one hop more", line(2, maxChain-1), ErrExitLong},
		{"the longest branch counts", joined([][2]int64{{2, 30}, {30, 31}, {2, 3}}, line(3, maxChain-2)), ErrExitLong},
		{"a loop past a long branch", joined(line(2, maxChain+2), back), ErrExitCycle},
		{"a loop before a long branch", joined(back, line(2, maxChain+2)), ErrExitCycle},
		{"a loop away from the node it came from", [][2]int64{{2, 3}, {3, 4}, {4, 3}}, ErrExitCycle},
		{"a loop behind a diamond", [][2]int64{{2, 3}, {2, 4}, {3, 5}, {4, 5}, {5, 6}, {6, 5}}, ErrExitCycle},
		{"a long loop", joined(line(2, maxChain+3), [][2]int64{{2 + maxChain + 3, 1}}), ErrExitCycle},
	} {
		if err := graphOf(c.edges...).chain(1, 2); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	// Forty diamonds in a row are 2^40 ways: a node walked whole is not walked again.
	var ladder [][2]int64
	for i := int64(0); i < 40; i++ {
		top := 2 + 3*i
		ladder = append(ladder, [2]int64{top, top + 1}, [2]int64{top, top + 2}, [2]int64{top + 1, top + 3}, [2]int64{top + 2, top + 3})
	}
	if err := graphOf(ladder...).chain(1, 2); !errors.Is(err, ErrExitLong) {
		t.Fatalf("a ladder of diamonds: %v", err)
	}
	// A node that goes drops its ways on: what led to it ends there.
	g := graphOf([2]int64{1, 2}, [2]int64{2, 3}, [2]int64{3, 1})
	g.drop(3)
	if err := g.chain(1, 2); err != nil {
		t.Fatalf("a way through a node gone: %v", err)
	}
}

// transitMatch is a rule's condition by the connection alone: a transit rule.
var transitMatch = RuleMatch{DomainSuffixes: []string{"example.ru"}}

// relay gives n its relay as a new exit gets it.
func (k *routingKit) relay(n db.Node) db.NodeRelay {
	k.t.Helper()
	r, err := EnsureRelay(k.ctx, k.st.Q, n, k.now, nil)
	if err != nil {
		k.t.Fatal(err)
	}
	return r
}

// relayRow is node id's relay as stored.
func (k *routingKit) relayRow(id int64) db.NodeRelay {
	k.t.Helper()
	r, err := k.st.Q.GetNodeRelay(k.ctx, id)
	if err != nil {
		k.t.Fatal(err)
	}
	return r
}

// setRules switches whether node id's relay takes its rules, in a transaction of its own.
func (k *routingKit) setRules(id int64, on bool) error {
	return k.st.Tx(k.ctx, func(q *db.Queries) error { return SetRelayRules(k.ctx, q, id, on) })
}

// routeRelay sends node id's relay on through node exit, in a transaction of its own.
func (k *routingKit) routeRelay(id, exit int64) error {
	return k.st.Tx(k.ctx, func(q *db.Queries) error { return SetRelayRoute(k.ctx, q, id, "node", exit, k.now, nil) })
}

// chainOf gives each of nodes its relay going on to the next one, written past the checks.
func (k *routingKit) chainOf(nodes ...db.Node) {
	k.t.Helper()
	for i, n := range nodes {
		k.relay(n)
		if i > 0 {
			k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", n.ID, nodes[i-1].ID)
		}
	}
}

// nodes makes n remote nodes named prefix0, prefix1…
func (k *routingKit) nodes(prefix string, n int) []db.Node {
	out := make([]db.Node, n)
	for i := range out {
		out[i] = k.node(fmt.Sprint(prefix, i))
	}
	return out
}

// memberNodes are nodes as a group's members, in order.
func memberNodes(nodes ...db.Node) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = fmt.Sprint("node:", n.ID)
	}
	return out
}

// transitRule gives node n a profile of its own with one transit rule, to kind id.
func (k *routingKit) transitRule(n db.Node, kind string, id int64) {
	k.t.Helper()
	p := k.profile(n.Name + "'s")
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: kind, TargetID: id})
	k.assign(n.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
}

// chainsHold fails the test when chain refuses a way of the transit graph as stored: a loop,
// or a chain too long.
func (k *routingKit) chainsHold() {
	k.t.Helper()
	g, err := loadTransit(k.ctx, k.st.Q)
	if err != nil {
		k.t.Fatal(err)
	}
	for from, next := range g.next {
		for _, to := range next {
			if err := g.chain(from, to); err != nil {
				k.t.Fatalf("%s → %s: %v", k.nodeName(from), k.nodeName(to), err)
			}
		}
	}
}

// moveExits moves what went out through node from, in a transaction of its own.
func (k *routingKit) moveExits(from int64) ([]MovedExit, error) {
	var moved []MovedExit
	err := k.st.Tx(k.ctx, func(q *db.Queries) error {
		var err error
		moved, err = MoveExits(k.ctx, q, from, k.now, nil)
		return err
	})
	return moved, err
}

// exitThrough sends the first protocol of the panel's own node out through node x
// (Inbounds.SetExits).
func (k *routingKit) exitThrough(x int64) {
	k.t.Helper()
	ins, err := k.st.Q.ListNodeInbounds(k.ctx, 1)
	if err != nil || len(ins) == 0 {
		k.t.Fatalf("the own node's protocols: %v", err)
	}
	if _, err := NewInbounds(k.st, nil, k.r.Now).SetExits(k.ctx, []int64{ins[0].ID}, "node", x); err != nil {
		k.t.Fatalf("a protocol through %s: %v", k.nodeName(x), err)
	}
}

// The transit graph holds every relay's route, and where the transit rules of a relay that
// takes its node's rules lead: a node, or the node members of an enabled group but the node
// itself. Rules that name inbounds or clients, or no condition, or are off, decide for the
// node's own users alone, and a relay that does not take the rules has none of them.
func TestLoadTransit(t *testing.T) {
	k := newRoutingKit(t)
	a, b, c, d, e := k.node("A"), k.node("B"), k.node("C"), k.node("D"), k.node("E")
	for _, n := range []db.Node{a, b, c, d, e} {
		k.relay(n)
	}
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", d.ID, c.ID)
	if err := k.setRules(e.ID, false); err != nil {
		t.Fatal(err)
	}
	ins, err := k.st.Q.ListInbounds(k.ctx)
	if err != nil {
		t.Fatal(err)
	}
	tariffs, err := k.st.Q.ListTariffs(k.ctx)
	if err != nil {
		t.Fatal(err)
	}
	g := k.group(EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{fmt.Sprint("node:", a.ID), fmt.Sprint("node:", c.ID), "direct"}, Enabled: true})
	off := k.group(EgressGroupInput{Name: "Off", Strategy: "fallback", Members: []string{fmt.Sprint("node:", d.ID)}})
	p := k.profile("P")
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: b.ID})
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetGroup, TargetID: g.ID})
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetGroup, TargetID: off.ID})
	k.rule(p.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetNode, TargetID: d.ID})
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DstPorts: []string{"443"}, InboundIDs: []int64{ins[0].ID}}, TargetKind: TargetNode, TargetID: d.ID})
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DstPorts: []string{"443"}, TariffIDs: []int64{tariffs[0].ID}}, TargetKind: TargetNode, TargetID: d.ID})
	k.rule(p.ID, RoutingRuleInput{Enabled: false, Match: transitMatch, TargetKind: TargetNode, TargetID: d.ID})
	k.assign(a.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
	k.assign(b.ID, NodeProfile{ProfileID: p.ID})
	k.assign(e.ID, NodeProfile{ProfileID: p.ID, Enabled: true})

	got, err := loadTransit(k.ctx, k.st.Q)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64][]int64{a.ID: {b.ID, c.ID}, c.ID: {d.ID}}
	if !reflect.DeepEqual(got.next, want) {
		t.Fatalf("the transit graph %v, want %v", got.next, want)
	}
}

// On relays alone the transit graph judges a relay's way on as CheckExit judges an exit through
// the relay for a node a hop before it: the same bound, the same loops.
func TestTransitChainCountsAsCheckExit(t *testing.T) {
	k := newRoutingKit(t)
	nodes := k.nodes("N", maxChain+2)
	k.chainOf(nodes...)
	g, err := loadTransit(k.ctx, k.st.Q)
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range nodes[1:] {
		r := nodes[i]
		want, got := CheckExit(k.ctx, k.st.Q, 1, r.ID), g.chain(r.ID, n.ID)
		if !errors.Is(got, want) {
			t.Errorf("%s → %s: %v, CheckExit 1 → %s says %v", r.Name, n.Name, got, r.Name, want)
		}
	}
	last, back := nodes[len(nodes)-1], nodes[len(nodes)-3]
	if want, got := CheckExit(k.ctx, k.st.Q, last.ID, back.ID), g.chain(last.ID, back.ID); !errors.Is(want, ErrExitCycle) || !errors.Is(got, ErrExitCycle) {
		t.Fatalf("a loop: %v, CheckExit says %v", got, want)
	}
}

// A relay made from now on takes its node's rules unless a loop or a chain too long comes of
// it, the way into it that made it included: a route set to it wins over its rules. A relay
// there was is left as it is, and the switch turned on by hand is refused where the panel left
// it off.
func TestEnsureRelayTakesRules(t *testing.T) {
	k := newRoutingKit(t)
	x, y := k.node("X"), k.node("Y")
	if r := k.relay(y); r.Rules != 1 || k.relayRow(y.ID).Rules != 1 {
		t.Fatalf("a new relay: %+v", r)
	}
	// X's rule leads to Y, Y's to X: X's relay, made for Y, would send Y's traffic back.
	px, py := k.profile("PX"), k.profile("PY")
	k.rule(px.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: y.ID})
	k.rule(py.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: x.ID})
	k.assign(x.ID, NodeProfile{ProfileID: px.ID, Enabled: true})
	k.assign(y.ID, NodeProfile{ProfileID: py.ID, Enabled: true})
	if r := k.relayRow(x.ID); r.Rules != 0 {
		t.Fatalf("a relay whose rules close a loop: %+v", r)
	}
	if r := k.relay(x); r.Rules != 0 || k.relayRow(x.ID).Rules != 0 {
		t.Fatalf("a relay there was: %+v", r)
	}

	// S's relay goes on to Z, whose rule leads back to S: the route is set, Z's rules stay off.
	s, z := k.node("S"), k.node("Z")
	k.relay(s)
	pz := k.profile("PZ")
	k.rule(pz.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: s.ID})
	k.assign(z.ID, NodeProfile{ProfileID: pz.ID, Enabled: true})
	if err := k.routeRelay(s.ID, z.ID); err != nil {
		t.Fatalf("S → Z: %v", err)
	}
	if r := k.relayRow(s.ID); r.ExitNodeID.Int64 != z.ID || k.relayRow(z.ID).Rules != 0 {
		t.Fatalf("S's route %+v, Z's relay %+v", r, k.relayRow(z.ID))
	}

	// T's relay goes on to W, whose rule leads into a chain of maxChain-2 hops: W's rules would
	// make the route one hop too long, so they stay off.
	tt, w := k.node("T"), k.node("W")
	k.relay(tt)
	far := k.nodes("L", maxChain-1)
	k.chainOf(far...)
	pw := k.profile("PW")
	k.rule(pw.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: far[0].ID})
	k.assign(w.ID, NodeProfile{ProfileID: pw.ID, Enabled: true})
	if err := k.routeRelay(tt.ID, w.ID); err != nil {
		t.Fatalf("T → W: %v", err)
	}
	if r := k.relayRow(w.ID); r.Rules != 0 {
		t.Fatalf("W's relay: %+v", r)
	}
	wantRoutingErr(t, k.setRules(w.ID, true), "rules", codeExitLong, "T → W")
}

// A new relay takes its node's rules only when every chain through it stays short enough, the
// chains before it too, and the change it is made for is taken either way. A's and X's rules
// lead into G, Y's into a chain of maxChain-3 hops: G taking X and Y makes A → X → Y one hop
// too long once both relays take their rules, so the relay made later goes without them,
// whatever Y's place among G's members.
func TestEnsureRelayKeepsTheChainsBefore(t *testing.T) {
	for _, c := range []struct {
		name           string
		xMade, yFirst  bool // X's relay is made by the change; Y is G's first member
		xRules, yRules int64
	}{
		{"X there, X first", false, false, 1, 0},
		{"X there, Y first", false, true, 1, 0},
		{"both made, X first", true, false, 1, 0},
		{"both made, Y first", true, true, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := newRoutingKit(t)
			a, x, y := k.node("A"), k.node("X"), k.node("Y")
			k.relay(a)
			if !c.xMade {
				k.relay(x)
			}
			far := k.nodes("L", maxChain-2)
			k.chainOf(far...)
			g := k.group(EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{"direct"}, Enabled: true})
			k.transitRule(a, TargetGroup, g.ID)
			k.transitRule(x, TargetGroup, g.ID)
			k.transitRule(y, TargetNode, far[0].ID)
			members := memberNodes(x, y)
			if c.yFirst {
				members = memberNodes(y, x)
			}
			if _, err := k.r.UpdateGroup(k.ctx, g.ID, EgressGroupInput{Name: "G", Strategy: "fallback", Members: members, Enabled: true}); err != nil {
				t.Fatalf("G of X and Y: %v", err)
			}
			if xr, yr := k.relayRow(x.ID), k.relayRow(y.ID); xr.Rules != c.xRules || yr.Rules != c.yRules {
				t.Fatalf("X's relay %+v, Y's %+v", xr, yr)
			}
			k.chainsHold()
		})
	}

	// Q's relay goes on to A, whose rule leads into G: Y's relay, made when G takes Y, would make
	// Q's route one hop too long and goes without its rules; Q's route is saved again as it is.
	k := newRoutingKit(t)
	q, a, y := k.node("Q"), k.node("A"), k.node("Y")
	k.relay(q)
	k.relay(a)
	if err := k.routeRelay(q.ID, a.ID); err != nil {
		t.Fatalf("Q → A: %v", err)
	}
	far := k.nodes("L", maxChain-2)
	k.chainOf(far...)
	g := k.group(EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{"direct"}, Enabled: true})
	k.transitRule(a, TargetGroup, g.ID)
	k.transitRule(y, TargetNode, far[0].ID)
	if _, err := k.r.UpdateGroup(k.ctx, g.ID, EgressGroupInput{Name: "G", Strategy: "fallback", Members: memberNodes(y), Enabled: true}); err != nil {
		t.Fatalf("G of Y: %v", err)
	}
	if r := k.relayRow(y.ID); r.Rules != 0 {
		t.Fatalf("Y's relay: %+v", r)
	}
	k.chainsHold()
	if err := k.routeRelay(q.ID, a.ID); err != nil {
		t.Fatalf("Q → A saved again: %v", err)
	}
}

// The relay's route to a node keeps the exit's own refusals and is judged over the transit
// graph, rules included, on the chains through the relay, before it and after it; a refusal
// writes nothing.
func TestSetRelayRoute(t *testing.T) {
	k := newRoutingKit(t)
	a, b := k.node("A"), k.node("B")
	k.relay(a)
	for _, c := range []struct {
		exit int64
		want error
	}{{a.ID, ErrExitSelf}, {9999, ErrNotFound}, {0, ErrNotFound}} {
		if err := k.routeRelay(a.ID, c.exit); !errors.Is(err, c.want) {
			t.Fatalf("A → %d: %v, want %v", c.exit, err, c.want)
		}
	}
	k.exec("UPDATE nodes SET enabled = 0 WHERE id = $1", b.ID)
	if err := k.routeRelay(a.ID, b.ID); !errors.Is(err, ErrExitOff) {
		t.Fatalf("a node switched off: %v", err)
	}
	k.exec("UPDATE nodes SET enabled = 1 WHERE id = $1", b.ID)
	// B's rule sends A's traffic back to A once B's relay takes its rules.
	p := k.profile("P")
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: a.ID})
	k.assign(b.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
	k.relay(b)
	if err := k.routeRelay(a.ID, b.ID); !errors.Is(err, ErrExitCycle) {
		t.Fatalf("A → B → A: %v", err)
	}
	if r := k.relayRow(a.ID); r.ExitNodeID.Valid {
		t.Fatalf("a refused route was written: %+v", r)
	}
	if err := k.setRules(b.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := k.routeRelay(a.ID, b.ID); err != nil || !k.relayKey(b.ID, a.ID) {
		t.Fatalf("A → B with B's rules off: %v, key %v", err, k.relayKey(b.ID, a.ID))
	}
	if err := k.st.Tx(k.ctx, func(q *db.Queries) error { return SetRelayRoute(k.ctx, q, a.ID, "warp", 0, k.now, nil) }); err != nil {
		t.Fatal(err)
	}
	if r := k.relayRow(a.ID); r.Outbound != "warp" || r.ExitNodeID.Valid {
		t.Fatalf("back to WARP: %+v", r)
	}
	// A's relay goes on to B again: B's route to X, whose relay goes on into a chain of
	// maxChain-3 hops, is short enough from B and one hop too long from A.
	if err := k.routeRelay(a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	x := k.node("X")
	k.relay(x)
	far := k.nodes("L", maxChain-2)
	k.chainOf(far...)
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[0].ID, x.ID)
	if err := k.routeRelay(b.ID, x.ID); !errors.Is(err, ErrExitLong) {
		t.Fatalf("B → X after A → B: %v", err)
	}
	if r := k.relayRow(b.ID); r.ExitNodeID.Valid {
		t.Fatalf("a refused route was written: %+v", r)
	}
	k.setRelayOut(a.ID, "direct")
	if err := k.routeRelay(b.ID, x.ID); err != nil {
		t.Fatalf("B → X with A's relay straight out: %v", err)
	}
}

// A relay's traffic came a hop before it at least, so its route is counted from the node of the
// protocol the traffic started at, as CheckExit counts an exit and as nodesync starts the
// relays: maxChain+1 hops from there are refused, with the protocol right before the relay or
// another relay between them.
func TestRelayRouteCountsFromTheProtocol(t *testing.T) {
	t.Run("the protocol before the relay", func(t *testing.T) {
		k := newRoutingKit(t)
		b := k.node("B")
		k.exitThrough(b.ID)
		far := k.nodes("C", maxChain)
		k.chainOf(far...)
		if err := k.routeRelay(b.ID, far[0].ID); !errors.Is(err, ErrExitLong) {
			t.Fatalf("B → C0 → … → C7 after the protocol through B: %v", err)
		}
		if r := k.relayRow(b.ID); r.ExitNodeID.Valid {
			t.Fatalf("a refused route was written: %+v", r)
		}
	})
	t.Run("a relay between", func(t *testing.T) {
		k := newRoutingKit(t)
		z, b := k.node("Z"), k.node("B")
		k.exitThrough(z.ID)
		if err := k.routeRelay(z.ID, b.ID); err != nil {
			t.Fatalf("Z → B: %v", err)
		}
		far := k.nodes("C", maxChain-1)
		k.chainOf(far...)
		if err := k.routeRelay(b.ID, far[0].ID); !errors.Is(err, ErrExitLong) {
			t.Fatalf("B → C0 → … → C6 after Z → B: %v", err)
		}
	})
}

// A relay sent the route it has gains no way on, so the route is not judged again: a chain a
// panel took before it counted the hop into a relay does not refuse a save of the relay's site or
// port, which sends the route as well. A route changed on such a chain is judged.
func TestSetRelayRouteKeepsTheRouteItHas(t *testing.T) {
	k := newRoutingKit(t)
	b := k.node("B")
	k.exitThrough(b.ID)
	far := k.nodes("C", maxChain)
	k.chainOf(far...)
	// B → C0 → … → C7 as a release that counted from the relay took it: maxChain+1 hops from the
	// panel's node.
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[0].ID, b.ID)
	for _, e := range [][2]db.Node{{b, far[0]}, {far[3], far[4]}} {
		if err := k.routeRelay(e[0].ID, e[1].ID); err != nil {
			t.Fatalf("%s → %s sent again: %v", e[0].Name, e[1].Name, err)
		}
	}
	y := k.node("Y")
	k.relay(y)
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[4].ID, y.ID)
	if err := k.routeRelay(far[3].ID, y.ID); !errors.Is(err, ErrExitLong) {
		t.Fatalf("C3 → Y → C4, a hop longer: %v", err)
	}
	if r := k.relayRow(far[3].ID); r.ExitNodeID.Int64 != far[4].ID {
		t.Fatalf("a refused route was written: %+v", r)
	}
}

// A cascade of maxChain hops from the protocol's node is taken, a route at a time and the
// protocol's exit saved again after them, and runs whole: every relay of it has a source, so
// nodesync starts it. A route one hop further is refused: nodesync would not start the relay it
// leads to.
func TestCascadeOfMaxChainHopsRuns(t *testing.T) {
	k := newRoutingKit(t)
	b := k.node("B")
	k.exitThrough(b.ID)
	relays := append([]db.Node{b}, k.nodes("C", maxChain-1)...) // maxChain hops from the panel's node
	for i, n := range relays[1:] {
		if err := k.routeRelay(relays[i].ID, n.ID); err != nil {
			t.Fatalf("%s → %s: %v", relays[i].Name, n.Name, err)
		}
	}
	k.exitThrough(b.ID)
	for _, n := range relays {
		if src, err := CurrentRelaySources(k.ctx, k.st.Q, n.ID); err != nil || len(src) == 0 {
			t.Fatalf("%s's relay runs for nobody: %v", n.Name, err)
		}
	}
	if err := k.routeRelay(relays[len(relays)-1].ID, k.node("C7").ID); !errors.Is(err, ErrExitLong) {
		t.Fatalf("one hop further: %v", err)
	}
}

// Turned on, the switch is judged on every chain through the relay, before it and after it: a
// loop or a chain too long refuses it by the two nodes' names, those of a route into the relay
// too, and leaves it as it was. Off, or as it is, it is never refused; a rule's node that is off
// does not refuse it.
func TestSetRelayRules(t *testing.T) {
	k := newRoutingKit(t)
	b, x := k.node("B"), k.node("X")
	k.relay(b)
	if err := k.setRules(b.ID, false); err != nil {
		t.Fatal(err)
	}
	p := k.profile("P")
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: x.ID})
	k.assign(b.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
	if err := k.routeRelay(x.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	wantRoutingErr(t, k.setRules(b.ID, true), "rules", codeExitCycle, "B → X")
	if r := k.relayRow(b.ID); r.Rules != 0 {
		t.Fatalf("a refused switch was written: %+v", r)
	}
	// Set as it is, the switch is not judged; off, it always goes.
	k.exec("UPDATE node_relays SET rules = 1 WHERE node_id = $1", b.ID)
	if err := k.setRules(b.ID, true); err != nil {
		t.Fatalf("on as it was: %v", err)
	}
	if err := k.setRules(b.ID, false); err != nil || k.relayRow(b.ID).Rules != 0 {
		t.Fatalf("off: %v", err)
	}
	// X off and going straight out: B's rule to it fails closed on B, no loop.
	k.exec("UPDATE node_relays SET exit_node_id = NULL WHERE node_id = $1", x.ID)
	k.exec("UPDATE nodes SET enabled = 0 WHERE id = $1", x.ID)
	if err := k.setRules(b.ID, true); err != nil || k.relayRow(b.ID).Rules != 1 {
		t.Fatalf("a rule's node switched off: %v", err)
	}
	// X's relay going on into a chain of maxChain-2 hops makes B → X one hop too long.
	if err := k.setRules(b.ID, false); err != nil {
		t.Fatal(err)
	}
	far := k.nodes("L", maxChain-1)
	k.chainOf(far...)
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[0].ID, x.ID)
	wantRoutingErr(t, k.setRules(b.ID, true), "rules", codeExitLong, "B → X")
	// X's relay going on one node later and P's going on to B: every way on from B is short
	// enough, and B's rule makes P's route one hop too long.
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[1].ID, x.ID)
	up := k.node("P")
	k.relay(up)
	if err := k.routeRelay(up.ID, b.ID); err != nil {
		t.Fatalf("P → B: %v", err)
	}
	wantRoutingErr(t, k.setRules(b.ID, true), "rules", codeExitLong, "P → B")
	if r := k.relayRow(b.ID); r.Rules != 0 {
		t.Fatalf("a refused switch was written: %+v", r)
	}
	if err := SetRelayRules(k.ctx, k.st.Q, 9999, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no relay: %v", err)
	}
}

// A routing change is judged as before for the node's own users, and then over the transit
// graph for the rules a relay takes: the same rule may close a loop on a node whose relay takes
// its rules and not on one whose relay does not.
func TestRoutingTransitLoops(t *testing.T) {
	k := newRoutingKit(t)
	a, b := k.node("A"), k.node("B")
	k.relay(a)
	k.relay(b)
	pb := k.profile("B's")
	k.rule(pb.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: a.ID})
	k.assign(b.ID, NodeProfile{ProfileID: pb.ID, Enabled: true})
	pa := k.profile("A's")
	k.assign(a.ID, NodeProfile{ProfileID: pa.ID, Enabled: true})
	toB := RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: b.ID}
	_, err := k.r.CreateRule(k.ctx, pa.ID, toB)
	wantRoutingErr(t, err, "target_id", codeExitCycle, "A → B")
	if got, err := k.r.GetProfile(k.ctx, pa.ID); err != nil || len(got.Rules) != 0 {
		t.Fatalf("a refused rule was saved: %+v %v", got.Rules, err)
	}
	// A's own users through B, whose rule sends them back to A's relay: they end there.
	if err := k.setRules(a.ID, false); err != nil {
		t.Fatal(err)
	}
	k.rule(pa.ID, toB)

	// A group of C and D used by a rule of both: two opposite ways at once.
	c, d := k.node("C"), k.node("D")
	k.relay(c)
	k.relay(d)
	g := k.group(EgressGroupInput{Name: "CD", Strategy: "fallback", Members: []string{"direct"}, Enabled: true})
	pg := k.profile("CD")
	k.rule(pg.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetGroup, TargetID: g.ID})
	k.assign(c.ID, NodeProfile{ProfileID: pg.ID, Enabled: true})
	k.assign(d.ID, NodeProfile{ProfileID: pg.ID, Enabled: true})
	_, err = k.r.UpdateGroup(k.ctx, g.ID, EgressGroupInput{Name: "CD", Strategy: "fallback", Members: []string{fmt.Sprint("node:", c.ID), fmt.Sprint("node:", d.ID)}, Enabled: true})
	wantRoutingErr(t, err, "members", codeExitCycle, "C → D")

	// EU of DE1 and NL1, used by a rule of both: DE1's relay takes the rules, NL1's does not.
	de, nl := k.node("DE1"), k.node("NL1")
	k.relay(de)
	k.relay(nl)
	if err := k.setRules(nl.ID, false); err != nil {
		t.Fatal(err)
	}
	eu := k.group(EgressGroupInput{Name: "EU", Strategy: "fallback", Members: []string{fmt.Sprint("node:", de.ID), fmt.Sprint("node:", nl.ID)}, Enabled: true})
	pe := k.profile("EU")
	ru := k.rule(pe.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetGroup, TargetID: eu.ID})
	k.assign(de.ID, NodeProfile{ProfileID: pe.ID, Enabled: true})
	k.assign(nl.ID, NodeProfile{ProfileID: pe.ID, Enabled: true})
	ru.Name = "RU"
	if _, err := k.r.UpdateRule(k.ctx, pe.ID, ru.ID, ruleInput(ru)); err != nil {
		t.Fatalf("the rule saved again: %v", err)
	}
	wantRoutingErr(t, k.setRules(nl.ID, true), "rules", codeExitCycle, "NL1 → DE1")
}

// A routing change is judged on the chains through each node whose transit rules it touched,
// before the node too: G taking Y, whose relay goes on into a chain of maxChain-3 hops, keeps
// every way on from A short enough and makes Q's route into A one hop too long, and is refused
// by that route.
func TestRoutingTransitChainsBefore(t *testing.T) {
	k := newRoutingKit(t)
	q, a, y := k.node("Q"), k.node("A"), k.node("Y")
	k.relay(q)
	k.relay(a)
	k.relay(y)
	if err := k.routeRelay(q.ID, a.ID); err != nil {
		t.Fatalf("Q → A: %v", err)
	}
	far := k.nodes("L", maxChain-2)
	k.chainOf(far...)
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[0].ID, y.ID)
	g := k.group(EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{"direct"}, Enabled: true})
	k.transitRule(a, TargetGroup, g.ID)
	_, err := k.r.UpdateGroup(k.ctx, g.ID, EgressGroupInput{Name: "G", Strategy: "fallback", Members: memberNodes(y), Enabled: true})
	wantRoutingErr(t, err, "members", codeExitLong, "Q → A")
}

// A node that goes takes its relay's ways on with it: the relays that went on through it go on
// through another node the transit graph allows, each seeing the moves before it, so two of them
// never end up going on through each other; a candidate's rules that lead back are respected.
func TestMoveExitsTransit(t *testing.T) {
	k := newRoutingKit(t)
	a, b, c := k.node("A"), k.node("B"), k.node("C")
	k.relay(a)
	k.relay(c)
	for _, src := range []int64{a.ID, c.ID} {
		if err := k.routeRelay(src, b.ID); err != nil {
			t.Fatal(err)
		}
	}
	// B's own way on, a chain of maxChain-1 hops of nodes that are off, does not count: B goes.
	far := k.nodes("L", maxChain)
	k.chainOf(far...)
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[0].ID, b.ID)
	k.exec("UPDATE nodes SET enabled = 0 WHERE name LIKE 'L%'")
	moved, err := k.moveExits(b.ID)
	if want := []MovedExit{{Node: a.ID, To: c.ID}, {Node: c.ID, To: 0}}; err != nil || !reflect.DeepEqual(moved, want) {
		t.Fatalf("moved %+v %v, want %+v", moved, err, want)
	}
	if r := k.relayRow(c.ID); r.ExitNodeID.Valid || !k.relayKey(c.ID, a.ID) {
		t.Fatalf("C's relay %+v, A's key at C %v", r, k.relayKey(c.ID, a.ID))
	}

	// E's relay goes on through F; G's rule leads to E, H has none: F going, E's relay goes on
	// through H.
	e, f, gn, h := k.node("E"), k.node("F"), k.node("G"), k.node("H")
	k.relay(e)
	k.relay(gn)
	if err := k.routeRelay(e.ID, f.ID); err != nil {
		t.Fatal(err)
	}
	pg := k.profile("G's")
	k.rule(pg.ID, RoutingRuleInput{Enabled: true, Match: transitMatch, TargetKind: TargetNode, TargetID: e.ID})
	k.assign(gn.ID, NodeProfile{ProfileID: pg.ID, Enabled: true})
	k.exec("UPDATE nodes SET enabled = 0 WHERE id IN ($1, $2, $3)", a.ID, b.ID, c.ID)
	moved, err = k.moveExits(f.ID)
	if want := []MovedExit{{Node: e.ID, To: h.ID}}; err != nil || !reflect.DeepEqual(moved, want) {
		t.Fatalf("moved %+v %v, want %+v", moved, err, want)
	}
	if r := k.relayRow(h.ID); r.Rules != 1 || k.relayRow(e.ID).ExitNodeID.Int64 != h.ID {
		t.Fatalf("H's new relay %+v", r)
	}
}

// A relay that went on through a node that goes is judged on the chains through it, before it
// too: X, whose relay goes on into a chain of maxChain-3 hops, keeps S's own way short enough
// and would make P's route into S one hop too long, so S goes on through H.
func TestMoveExitsKeepsTheChainsBefore(t *testing.T) {
	k := newRoutingKit(t)
	p, s, f, x, h := k.node("P"), k.node("S"), k.node("F"), k.node("X"), k.node("H")
	k.relay(p)
	k.relay(s)
	if err := k.routeRelay(p.ID, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := k.routeRelay(s.ID, f.ID); err != nil {
		t.Fatal(err)
	}
	k.relay(x)
	far := k.nodes("L", maxChain-2)
	k.chainOf(far...)
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", far[0].ID, x.ID)
	k.exec("UPDATE nodes SET enabled = 0 WHERE name LIKE 'L%'")
	moved, err := k.moveExits(f.ID)
	if want := []MovedExit{{Node: s.ID, To: h.ID}}; err != nil || !reflect.DeepEqual(moved, want) {
		t.Fatalf("moved %+v %v, want %+v", moved, err, want)
	}
	k.chainsHold()
	k.setRelayOut(p.ID, "direct")
	if err := k.routeRelay(s.ID, x.ID); err != nil {
		t.Fatalf("S → X with P's relay straight out: %v", err)
	}
}
