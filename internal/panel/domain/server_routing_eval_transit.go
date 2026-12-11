package domain

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/store/db"
)

// The route test of transit: what another node passes through the node's relay
// (nodeapi.RelayListener), as internal/node writes the node's rules for it. The relay meets the
// REJECT rules that hold for everyone first: the private networks, port 25 and the egress
// filters closed for everyone, but for a name a client with a slot may reach. Of the server's
// routing only the transit rules take it (TransitRule), while the relay takes the node's rules
// (node_relays.rules) and the node's release knows them (nodeapi.TransitRulesSince). What no
// rule takes goes by the relay's route, then by WARP's own routes, then straight out.

// TransitLookup says whether node n is known to run a release whose rules do not take the
// traffic other nodes relay through it (nodeapi.TransitRulesSince); nil knows of none.
type TransitLookup func(n db.Node) bool

// loadRelay reads what a test of transit comes in by: the node's relay, refused on field
// "transit" when the node has none (no node passes through it), and whether the node's release
// runs the transit rules (outdated). It runs after the filters are read: their allowed names
// need the clients with a slot.
func (t *routeTest) loadRelay(ctx context.Context, q *db.Queries, outdated TransitLookup) error {
	r, err := q.GetNodeRelay(ctx, t.node.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return routingErr("transit", codeTestNoRelay, nil)
	}
	if err != nil {
		return err
	}
	t.relay, t.outdated = &r, outdated != nil && outdated(t.node)
	return t.loadSlotted(ctx, q)
}

// loadSlotted keeps the clients with a slot: nodesync's nodeFilters sends the node the allowed
// names of no other client. Read only when a name allowed may open a domain closed for everyone.
func (t *routeTest) loadSlotted(ctx context.Context, q *db.Queries) error {
	e := t.filters.Egress
	if !e.Enabled || len(e.Domains) == 0 || !slices.ContainsFunc(e.Sites, func(s filters.SiteFilterOverride) bool { return s.Allow }) {
		return nil
	}
	owners, err := q.ListSlotUsers(ctx)
	if err != nil {
		return err
	}
	t.slotted = make(map[int64]bool, len(owners))
	for _, o := range owners {
		t.slotted[o.UserID] = true
	}
	return nil
}

// relayPasses says whether the relay passes a block for everyone by allowed name s: s is a
// client's with a slot, and the connection goes to it or a name under it. The node lets the relay
// through wherever it lets such a client (internal/node/filters.go's addException): the entry
// node decided for its own client.
func (t *routeTest) relayPasses(s filters.SiteFilterOverride) bool {
	return t.relay != nil && t.slotted[s.UserID] && t.suffixOf(s.Domain)
}

// runsRules says whether the node runs its rules for the connection: for its own clients
// always, for the relay while the relay takes them and the node's release knows them.
func (t *routeTest) runsRules() bool {
	return t.relay == nil || t.relay.Rules != 0 && !t.outdated
}

// relayRoute is where the relay sends what no rule took, as internal/node writes it: on through
// another node (cascade.go's exitRules, ahead of WARP's), failing closed while that node is off
// (target); or to the node's WARP (warp.go's warpRules, which name the relay only while the
// node has WARP: without it the relay goes straight out, as an inbound set to WARP does). false
// when the relay goes straight out, past WARP's own routes first, and for a client's test.
func (t *routeTest) relayRoute(res RouteTestResult) (RouteTestResult, bool) {
	switch r := t.relay; {
	case r == nil:
		return res, false
	case r.ExitNodeID.Valid:
		target, outbound := t.target(TargetNode, r.ExitNodeID.Int64)
		return leave(res, StageRelay, target, outbound), true
	case r.Outbound == "warp" && t.warp != nil:
		return leave(res, StageRelay, RouteTarget{Kind: TargetWarp, Name: nodeapi.RouteWarp}, nodeapi.RouteWarp), true
	}
	return res, false
}
