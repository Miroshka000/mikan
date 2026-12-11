package domain

import (
	"context"
	"maps"
	"slices"

	"mikan/internal/panel/store/db"
)

// Transit is the traffic other nodes relay through a node. It goes on from the node's relay by
// the node's transit edges alone: the relay's route to another node (exit_node_id) and, while
// the relay takes the node's rules (node_relays.rules), the nodes its transit rules lead to.
// A loop that never ends needs a cycle of transit edges, and a cascade has at most maxChain
// hops from the node its traffic started at, so every change that adds edges at a node is
// judged over the whole transit graph after it is written, on the chains through the node,
// before it and after it (transitGraph.checkThrough). The ways of a node's own users (an
// inbound's exit, its rules for them) keep CheckExit: they end at the first relay they reach,
// which goes on by its transit edges.

// TransitRule says whether a rule of a node whose relay takes the node's rules takes the
// traffic other nodes relay through it as well: it names no inbound and no client, and
// decides by the connection itself (its destination, a port or the network). A rule of no
// condition takes none of it: what no rule takes goes by the relay's route.
func TransitRule(m RuleMatch) bool {
	return len(m.InboundIDs) == 0 && !m.hasAudience() && m.hasTraffic()
}

// transitGraph is where the traffic of each node's relay goes on to. Every node is in it,
// disabled ones and relays nobody leaves through now too: a loop is one whatever runs today.
type transitGraph struct {
	next map[int64][]int64 // node → the nodes its relay's traffic goes on to, each once
	// rules are the transit rules of the relays that take their node's rules, as
	// ListRoutingRuleTargets has them, and groups the groups they may name: useExits judges
	// the ways of the rules a change touched.
	rules  []db.ListRoutingRuleTargetsRow
	groups map[int64]EgressGroup
}

func newTransitGraph() *transitGraph {
	return &transitGraph{next: map[int64][]int64{}}
}

// loadTransit reads the transit graph: every relay's route, and the ways of the transit rules
// of the relays that take their node's rules, through the groups they name.
func loadTransit(ctx context.Context, q *db.Queries) (*transitGraph, error) {
	relays, err := q.ListNodeRelays(ctx)
	if err != nil {
		return nil, err
	}
	g := newTransitGraph()
	ruled := false
	for _, r := range relays {
		if r.ExitNodeID.Valid {
			g.add(r.NodeID, r.ExitNodeID.Int64)
		}
		ruled = ruled || r.Rules != 0
	}
	if !ruled {
		return g, nil
	}
	if g.rules, err = transitRules(ctx, q); err != nil {
		return nil, err
	}
	if len(g.rules) == 0 {
		return g, nil
	}
	if g.groups, err = groupsByID(ctx, q); err != nil {
		return nil, err
	}
	for _, e := range g.ruleEdges(func(db.ListRoutingRuleTargetsRow) bool { return true }) {
		g.add(e.from, e.to)
	}
	return g, nil
}

// transitRules are the enabled rules that lead to a node or a group of the enabled profiles of
// the nodes whose relay takes their rules, those of them that take transit (TransitRule).
func transitRules(ctx context.Context, q *db.Queries) ([]db.ListRoutingRuleTargetsRow, error) {
	rows, err := q.ListTransitRuleTargets(ctx)
	if err != nil {
		return nil, err
	}
	var out []db.ListRoutingRuleTargetsRow
	for _, row := range rows {
		m, err := ruleMatch(row.RuleID, row.MatchJson)
		if err != nil {
			return nil, err
		}
		if TransitRule(m) {
			out = append(out, db.ListRoutingRuleTargetsRow{NodeID: row.NodeID, RuleID: row.RuleID, TargetKind: row.TargetKind, TargetID: row.TargetID})
		}
	}
	return out, nil
}

// add notes that the traffic of node from's relay goes on to node to. A node's own node is
// the way straight out, no edge.
func (g *transitGraph) add(from, to int64) {
	if from != to && !slices.Contains(g.next[from], to) {
		g.next[from] = append(g.next[from], to)
	}
}

// remove takes the way on from node from to node to out of the graph.
func (g *transitGraph) remove(from, to int64) {
	g.next[from] = slices.DeleteFunc(g.next[from], func(n int64) bool { return n == to })
}

// drop takes node n's ways on out of the graph: n is going, and what still leads to it ends
// there.
func (g *transitGraph) drop(n int64) { delete(g.next, n) }

// ruleEdges are the ways the transit rules keep takes make (routingEdges).
func (g *transitGraph) ruleEdges(keep func(db.ListRoutingRuleTargetsRow) bool) []nodeEdge {
	return routingEdges(g.rules, g.groups, keep)
}

// chain says whether the traffic of node from's relay may go on to node to: no way on from to
// comes back to a node on the way there, from included (ErrExitCycle), and none is longer than
// a cascade may be (ErrExitLong): to and maxChain-2 more nodes. A relay is never where its
// traffic starts: it came from the node of a protocol or of a rule that leads to the relay, a
// hop before it at least, so the cascade from that node stays within maxChain hops, as
// CheckExit counts them and as nodesync starts the relays (Cascade.relayLive). A loop is named before a length, whichever the walk meets first. It
// looks at what comes after from alone: a change at a node is judged on the chains before it
// too (checkThrough).
func (g *transitGraph) chain(from, to int64) error {
	w := transitWalk{next: g.next, onPath: map[int64]bool{from: true}, hops: map[int64]int{}}
	hops, err := w.longest(to)
	if err != nil {
		return err
	}
	if hops >= maxChain-1 {
		return ErrExitLong
	}
	return nil
}

// checkFrom judges every way on from node n's relay (chain): the first one refused, and why.
func (g *transitGraph) checkFrom(n int64) (nodeEdge, error) {
	for _, to := range g.next[n] {
		if err := g.chain(n, to); err != nil {
			return nodeEdge{from: n, to: to}, err
		}
	}
	return nodeEdge{}, nil
}

// checkThrough judges the chains through node n, before it and after it, each way as chain
// does: every way on from n (checkFrom), then every way into n or into a node that leads to n
// (feeders); the first one refused, and why. A change of n's ways on lengthens only the chains
// through n, and every loop it closes goes through those ways, which checkFrom walks. The ways
// are taken by their nodes' ids, so a refusal names the same way each time.
func (g *transitGraph) checkThrough(n int64) (nodeEdge, error) {
	if e, err := g.checkFrom(n); err != nil {
		return e, err
	}
	feeders := g.feeders(n)
	for _, from := range slices.Sorted(maps.Keys(feeders)) {
		for _, to := range g.next[from] {
			if to != n && !feeders[to] {
				continue
			}
			if err := g.chain(from, to); err != nil {
				return nodeEdge{from: from, to: to}, err
			}
		}
	}
	return nodeEdge{}, nil
}

// feeders are the nodes whose relay's traffic may come to node n, one hop before it or more:
// the graph walked backwards from n, n left out.
func (g *transitGraph) feeders(n int64) map[int64]bool {
	back := map[int64][]int64{}
	for from, next := range g.next {
		for _, to := range next {
			back[to] = append(back[to], from)
		}
	}
	out := map[int64]bool{}
	todo := []int64{n}
	for len(todo) > 0 {
		cur := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, from := range back[cur] {
			if from != n && !out[from] {
				out[from] = true
				todo = append(todo, from)
			}
		}
	}
	return out
}

// allowsWay says whether the chains through node from, before it and after it, pass with a way
// on from it to node to (checkThrough). The graph is left as it was: a pick among nodes writes
// nothing for each node it tries.
func (g *transitGraph) allowsWay(from, to int64) bool {
	if !slices.Contains(g.next[from], to) {
		g.add(from, to)
		defer g.remove(from, to)
	}
	_, err := g.checkThrough(from)
	return err == nil
}

// transitWalk is one walk of the graph, depth first: the nodes on the way now, which a way
// coming back to closes a loop, and each node walked whole with the hops of its longest way
// on, which another way that reaches it reuses: the walk meets every node and edge once.
type transitWalk struct {
	next   map[int64][]int64
	onPath map[int64]bool
	hops   map[int64]int
}

// longest is the hops of the longest way on from node n; ErrExitCycle when a way comes back
// to a node on the way.
func (w *transitWalk) longest(n int64) (int, error) {
	if w.onPath[n] {
		return 0, ErrExitCycle
	}
	if h, ok := w.hops[n]; ok {
		return h, nil
	}
	w.onPath[n] = true
	most := 0
	for _, to := range w.next[n] {
		h, err := w.longest(to)
		if err != nil {
			return 0, err
		}
		most = max(most, h+1)
	}
	delete(w.onPath, n)
	w.hops[n] = most
	return most, nil
}
