package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/warp"
)

// routeTest is a connection the route test follows through a node's rules, with what the
// rules ask of it.
type routeTest struct {
	r    *Routing
	node db.Node
	host string // the name the connection asks for; "" for an address
	// addrs are the address, or the ones the name resolves to: the node looks a name up at
	// its first IP rule (its private networks'), and every IP rule after sees the answer.
	addrs   []netip.Addr
	port    int
	network string
	inbound *db.Inbound // nil: any
	user    *routeClient
	ownIns  map[int64]bool // the node's inbounds
	routing NodeRouting
	nodes   map[int64]db.Node
	warp    *warp.Routes // nil: the node has no WARP
	filters filters.Config
	clients []routeClient // the clients with a slot, read for the first rule with an audience
	loaded  bool
	// relay is the node's relay a test of transit comes in by; nil for a client's test.
	relay    *db.NodeRelay
	outdated bool           // the node's release runs no rule for the relay (TransitLookup)
	slotted  map[int64]bool // the clients with a slot, whose allowed names the relay passes by
}

// routeClient is a client as the rules select them.
type routeClient struct {
	id, tariff, folder, group int64
}

// EvaluateRoute follows a connection through node id's rules as the node orders them
// (StagePrivate to StageDefault) and says where it leaves. A rule whose geo base the panel
// does not hold is StepUnknownGeo, and the test goes on past it. A test of transit (in.Transit)
// follows what another node passes through the node's relay; outdated is the API's word on
// whether the node's release runs the transit rules, the domain having no node's health.
func (r *Routing) EvaluateRoute(ctx context.Context, nodeID int64, in RouteTestInput, outdated TransitLookup) (RouteTestResult, error) {
	host, addr, ok := testHost(in.Host)
	if !ok {
		return RouteTestResult{}, routingErr("host", codeTestHost, refusedValue(in.Host))
	}
	// The relay carries other nodes' traffic: no inbound of this node's and no client.
	if in.Transit && (in.InboundID != 0 || in.UserID != 0) {
		return RouteTestResult{}, routingErr("transit", codeTestTransit, nil)
	}
	t, err := r.loadRouteTest(ctx, nodeID, in, outdated)
	if err != nil {
		return RouteTestResult{}, err
	}
	t.host = host
	res := RouteTestResult{Trace: []RouteStep{}}
	if t.relay != nil {
		res.RelayRules, res.RulesOutdated = t.relay.Rules != 0, t.outdated
	}
	if addr.IsValid() {
		t.addrs = []netip.Addr{addr}
	} else if addrs, err := r.lookup(ctx, host); err == nil {
		// A name that does not resolve matches no IP rule, on the node as here.
		for _, a := range addrs {
			t.addrs = append(t.addrs, a.Unmap())
			res.Resolved = append(res.Resolved, a.Unmap().String())
		}
	}
	return t.run(ctx, res)
}

// testHost reads the route test's host: an address, or a name as the nodes match it.
func testHost(s string) (host string, addr netip.Addr, ok bool) {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		return "", a.Unmap(), a.Zone() == ""
	}
	host, ok = nodeapi.CanonExactDomain(s)
	return host, netip.Addr{}, ok
}

func (r *Routing) loadRouteTest(ctx context.Context, nodeID int64, in RouteTestInput, outdated TransitLookup) (*routeTest, error) {
	q := r.Store.Q
	node, err := q.GetNode(ctx, nodeID)
	if err != nil {
		return nil, notFound(err)
	}
	t := &routeTest{r: r, node: node, port: in.Port, network: in.Network, ownIns: map[int64]bool{}, nodes: map[int64]db.Node{}}
	if err := t.loadInbound(ctx, q, in.InboundID); err != nil {
		return nil, err
	}
	if err := t.loadUser(ctx, q, in.UserID); err != nil {
		return nil, err
	}
	if t.filters, err = filters.Load(ctx, settings.New(q)); err != nil {
		return nil, err
	}
	if in.Transit {
		if err := t.loadRelay(ctx, q, outdated); err != nil {
			return nil, err
		}
	}
	if t.routing, err = LoadNodeRouting(ctx, q, nodeID); err != nil {
		return nil, err
	}
	nodes, err := q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		t.nodes[n.ID] = n
	}
	return t, t.loadWarp(ctx, q)
}

// loadInbound reads the node's inbounds and the one the connection came by (id 0: any).
func (t *routeTest) loadInbound(ctx context.Context, q *db.Queries, id int64) error {
	ins, err := q.ListNodeInbounds(ctx, t.node.ID)
	if err != nil {
		return err
	}
	for i, in := range ins {
		t.ownIns[in.ID] = true
		if in.ID == id {
			t.inbound = &ins[i]
		}
	}
	if id != 0 && t.inbound == nil {
		return routingErr("inbound_id", codeMatchInbound, id)
	}
	return nil
}

// loadUser reads the client the connection is of (id 0: none).
func (t *routeTest) loadUser(ctx context.Context, q *db.Queries, id int64) error {
	if id == 0 {
		return nil
	}
	u, err := q.GetUser(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return routingErr("user_id", codeMatchUser, id)
	}
	if err != nil {
		return err
	}
	group, err := UserGroup(ctx, q, u)
	t.user = &routeClient{id: u.ID, tariff: u.TariffID.Int64, folder: u.FolderID.Int64, group: group}
	return err
}

// loadWarp reads the node's WARP and the domains and networks it carries.
func (t *routeTest) loadWarp(ctx context.Context, q *db.Queries) error {
	w, err := q.GetNodeWarp(ctx, t.node.ID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && w.Enabled == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	var lines []string
	if err := json.Unmarshal([]byte(w.Routes), &lines); err != nil {
		return err
	}
	// The node gets the routes ParseRoutes takes and nothing of the rest.
	routes, _ := warp.ParseRoutes(lines)
	t.warp = &routes
	return nil
}

// run takes the connection through the node's stages in their order.
func (t *routeTest) run(ctx context.Context, res RouteTestResult) (RouteTestResult, error) {
	reject := RouteTarget{Kind: TargetReject, Name: nodeapi.RouteReject}
	switch {
	case slices.ContainsFunc(t.addrs, func(a netip.Addr) bool { return !netaddr.IsPublic(a) }):
		return leave(res, StagePrivate, reject, nodeapi.RouteReject), nil
	case t.port == 25:
		return leave(res, StageSMTP, reject, nodeapi.RouteReject), nil
	case t.egressRejects():
		return leave(res, StageEgress, reject, nodeapi.RouteReject), nil
	}
	matched, err := t.runRules(ctx, &res)
	if err != nil || matched {
		return res, err
	}
	if out, ok := t.relayRoute(res); ok {
		return out, nil
	}
	if in := t.inbound; in != nil && in.ExitNodeID.Valid {
		target, outbound := t.target(TargetNode, in.ExitNodeID.Int64)
		return leave(res, StageExit, target, outbound), nil
	}
	if t.viaWarp() {
		return leave(res, StageWarp, RouteTarget{Kind: TargetWarp, Name: nodeapi.RouteWarp}, nodeapi.RouteWarp), nil
	}
	return leave(res, StageDefault, RouteTarget{Kind: TargetDirect, Name: nodeapi.RouteDirect}, nodeapi.RouteDirect), nil
}

func leave(res RouteTestResult, stage string, target RouteTarget, outbound string) RouteTestResult {
	res.Stage, res.Target, res.Outbound = stage, target, outbound
	return res
}

// runRules looks at the node's rules in order up to the first that matches, each a step of
// the trace; at none while the node runs none for the relay (runsRules).
func (t *routeTest) runRules(ctx context.Context, res *RouteTestResult) (bool, error) {
	if !t.runsRules() {
		return false, nil
	}
	for _, rule := range t.routing.Rules {
		step, err := t.step(ctx, rule.Match)
		if err != nil {
			return false, err
		}
		res.Trace = append(res.Trace, RouteStep{ProfileID: rule.ProfileID, RuleID: rule.ID, Result: step})
		if step == StepMatch {
			target, outbound := t.target(rule.TargetKind, rule.TargetID)
			res.Stage, res.ProfileID, res.RuleID, res.Target, res.Outbound = StageRouting, rule.ProfileID, rule.ID, target, outbound
			return true, nil
		}
	}
	return false, nil
}

// step is what the node makes of one rule for the connection. The relay goes past every rule
// the node runs but a transit one: the node writes the others for its own clients alone.
func (t *routeTest) step(ctx context.Context, m RuleMatch) (string, error) {
	if len(m.InboundIDs) > 0 && !slices.ContainsFunc(m.InboundIDs, func(id int64) bool { return t.ownIns[id] }) {
		return StepSkip, nil
	}
	if m.hasAudience() {
		here, err := t.audienceHere(ctx, m)
		if err != nil || !here {
			return StepSkip, err
		}
	}
	if t.relay != nil && !TransitRule(m) {
		return StepNotTransit, nil
	}
	if len(m.Geosites) > 0 && !t.geoLoaded(nodeapi.GeoSite) || len(m.GeoIPs) > 0 && !t.geoLoaded(nodeapi.GeoIP) {
		return StepUnknownGeo, nil
	}
	if t.from(m) && t.traffic(m) != m.Invert {
		return StepMatch, nil
	}
	return StepMiss, nil
}

func (t *routeTest) geoLoaded(kind string) bool { return t.r.Geo != nil && t.r.Geo.Loaded(kind) }

// traffic says whether the connection itself is what m sets: the destination (any of its
// lists), a port and the network. Invert turns this around.
func (t *routeTest) traffic(m RuleMatch) bool {
	if m.hasDestination() && !t.destination(m) {
		return false
	}
	if len(m.DstPorts) > 0 && !slices.ContainsFunc(m.DstPorts, t.portIn) {
		return false
	}
	return m.Network == "" || m.Network == t.network
}

// from says whether the connection comes in by one of m's inbounds and from one of its
// clients, when m names them: these narrow the rule inverted or not.
func (t *routeTest) from(m RuleMatch) bool {
	if len(m.InboundIDs) > 0 && (t.inbound == nil || !slices.Contains(m.InboundIDs, t.inbound.ID)) {
		return false
	}
	return !m.hasAudience() || t.user != nil && t.user.inRule(m)
}

// destination says whether the connection goes where any of m's destination lists says.
func (t *routeTest) destination(m RuleMatch) bool {
	named := t.host != ""
	return named && slices.Contains(m.Domains, t.host) ||
		slices.ContainsFunc(m.DomainSuffixes, t.suffixOf) ||
		named && slices.ContainsFunc(m.DomainKeywords, func(k string) bool { return strings.Contains(t.host, k) }) ||
		named && slices.ContainsFunc(m.Geosites, func(s string) bool { return t.r.Geo.MatchSite(s, t.host) }) ||
		slices.ContainsFunc(m.IPCIDRs, t.inNetwork) ||
		slices.ContainsFunc(m.GeoIPs, func(c string) bool {
			return slices.ContainsFunc(t.addrs, func(a netip.Addr) bool { return t.r.Geo.MatchIP(c, a) })
		})
}

// suffixOf says whether the host is d or a name under it.
func (t *routeTest) suffixOf(d string) bool {
	return t.host != "" && (t.host == d || strings.HasSuffix(t.host, "."+d))
}

// inNetwork says whether an address of the connection is in network n.
func (t *routeTest) inNetwork(n string) bool {
	p, ok := nodeapi.CanonNetwork(n)
	return ok && slices.ContainsFunc(t.addrs, p.Contains)
}

// portIn says whether the port is spec: one port or a range, as CanonPorts writes them.
func (t *routeTest) portIn(spec string) bool {
	lo, hi, isRange := strings.Cut(spec, "-")
	if !isRange {
		hi = lo
	}
	a, errA := strconv.Atoi(lo)
	b, errB := strconv.Atoi(hi)
	return errA == nil && errB == nil && t.port >= a && t.port <= b
}

// hasDestination says whether m decides by where the connection goes.
func (m RuleMatch) hasDestination() bool {
	return len(m.Domains)+len(m.DomainSuffixes)+len(m.DomainKeywords)+len(m.Geosites)+len(m.IPCIDRs)+len(m.GeoIPs) > 0
}

// hasAudience says whether m selects clients.
func (m RuleMatch) hasAudience() bool { return len(m.UserIDs)+len(m.GroupIDs)+len(m.TariffIDs) > 0 }

// inRule says whether c is one of m's clients: by itself, its server group or its tariff.
func (c routeClient) inRule(m RuleMatch) bool {
	return slices.Contains(m.UserIDs, c.id) || c.group != 0 && slices.Contains(m.GroupIDs, c.group) ||
		c.tariff != 0 && slices.Contains(m.TariffIDs, c.tariff)
}

// audienceHere says whether some client of m's audience has a slot: every node holds every
// slot, and a rule whose clients have none is left out (nodeapi.RoutingRule.Audience).
func (t *routeTest) audienceHere(ctx context.Context, m RuleMatch) (bool, error) {
	if !t.loaded {
		clients, err := slotClients(ctx, t.r.Store.Q)
		if err != nil {
			return false, err
		}
		t.clients, t.loaded = clients, true
	}
	return slices.ContainsFunc(t.clients, func(c routeClient) bool { return c.inRule(m) }), nil
}

// slotClients are the clients with a slot of their own or of a bound device.
func slotClients(ctx context.Context, q *db.Queries) ([]routeClient, error) {
	owners, err := q.ListSlotUsers(ctx)
	if err != nil {
		return nil, err
	}
	users, err := q.ListUsersByIDs(ctx, uniqueInOrder(idsOf(owners, func(o db.ListSlotUsersRow) int64 { return o.UserID })))
	if err != nil {
		return nil, err
	}
	members, err := UserGroupIDs(ctx, q)
	if err != nil {
		return nil, err
	}
	tariffGroups, err := TariffGroupIDs(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]routeClient, len(users))
	for i, u := range users {
		out[i] = routeClient{id: u.ID, tariff: u.TariffID.Int64, folder: u.FolderID.Int64,
			group: GroupOf(members[u.ID], tariffGroups[u.TariffID.Int64])}
	}
	return out, nil
}

// target is where a matching rule, an inbound's cascade or the relay's route sends the
// connection, by the name the node's config gives it: a way out that is not there or is off
// fails closed, as REJECT, as a cascade's exit the node cannot reach does (nodesync's
// unreachableExit). A cascade's exit is never the node itself: the panel refuses that
// (ErrExitSelf).
func (t *routeTest) target(kind string, id int64) (RouteTarget, string) {
	rt := RouteTarget{Kind: kind, ID: id}
	up, name := true, nodeapi.RouteReject
	switch kind {
	case TargetDirect:
		rt.Name, name = nodeapi.RouteDirect, nodeapi.RouteDirect
	case TargetWarp:
		rt.Name, name, up = nodeapi.RouteWarp, nodeapi.RouteWarp, t.warp != nil
	case TargetNode:
		n, ok := t.nodes[id]
		rt.Name, name, up = n.Name, nodeapi.ExitName(id), ok && n.Enabled != 0
		if id == t.node.ID {
			name, up = nodeapi.RouteDirect, true
		}
	case TargetExt:
		o, ok := t.routing.Outbounds[id]
		rt.Name, name, up = o.Name, nodeapi.ExtName(id), ok && o.Enabled
	case TargetGroup:
		g, ok := t.routing.Groups[id]
		rt.Name, name, up = g.Name, nodeapi.GroupName(id), ok && g.Enabled && slices.ContainsFunc(g.Members, t.memberUp)
	default:
		rt.Name = nodeapi.RouteReject
	}
	if !up {
		return rt, nodeapi.RouteReject
	}
	return rt, name
}

// memberUp says whether a group's member has a way out on the node.
func (t *routeTest) memberUp(s string) bool {
	m, ok := parseMember(s)
	switch {
	case !ok:
		return false
	case m.kind == MemberDirect:
		return true
	case m.kind == MemberWarp:
		return t.warp != nil
	case m.kind == TargetExt:
		o, ok := t.routing.Outbounds[m.id]
		return ok && o.Enabled
	}
	n, ok := t.nodes[m.id]
	return m.id == t.node.ID || ok && n.Enabled != 0
}

// viaWarp says whether the node sends the connection to WARP: its inbound is set to, or
// WARP's domains or networks take it.
func (t *routeTest) viaWarp() bool {
	if t.warp == nil {
		return false
	}
	if in := t.inbound; in != nil && in.Outbound == "warp" {
		return true
	}
	return slices.ContainsFunc(t.warp.Domains, t.suffixOf) || slices.ContainsFunc(t.warp.CIDRs, t.inNetwork)
}
