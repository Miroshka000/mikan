package domain

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"mikan/internal/panel/store/db"
)

// The kinds of what still names a node, an external proxy or a group (RoutingRef.Kind).
const (
	refRule  = "rule"
	refGroup = "group"
	refNode  = "node"
)

// nodeEdge: node from sends traffic out through node to by the routing.
type nodeEdge struct{ from, to int64 }

// routingEdges are the ways through other nodes the rows keep takes make, each once, in the
// order of the rows: a rule's node, or the node members of the enabled group it names. A
// node's own node is the way straight out, no edge.
func routingEdges(rows []db.ListRoutingRuleTargetsRow, groups map[int64]EgressGroup, keep func(db.ListRoutingRuleTargetsRow) bool) []nodeEdge {
	seen := map[nodeEdge]bool{}
	var out []nodeEdge
	for _, row := range rows {
		if !keep(row) {
			continue
		}
		for _, to := range targetNodes(row.TargetKind, row.TargetID, groups) {
			e := nodeEdge{from: row.NodeID, to: to}
			if to != row.NodeID && !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	return out
}

// targetNodes are the nodes a target sends traffic to: the node itself, or the node members of
// an enabled group.
func targetNodes(kind string, id int64, groups map[int64]EgressGroup) []int64 {
	switch kind {
	case TargetNode:
		return []int64{id}
	case TargetGroup:
		g, ok := groups[id]
		if !ok || !g.Enabled {
			return nil
		}
		var out []int64
		for _, s := range g.Members {
			if m, ok := parseMember(s); ok && m.kind == TargetNode {
				out = append(out, m.id)
			}
		}
		return out
	}
	return nil
}

// RoutingExits are the nodes each node sends traffic out through by the server's routing:
// source → exits, through the enabled rules of its enabled profiles that name a node and
// the node members of the enabled groups those rules name. Disabled nodes are left in: the
// cascade (NewCascade) judges which are on.
func RoutingExits(ctx context.Context, q *db.Queries) (map[int64][]int64, error) {
	rows, err := q.ListRoutingRuleTargets(ctx)
	if err != nil || len(rows) == 0 {
		return map[int64][]int64{}, err
	}
	groups, err := groupsByID(ctx, q)
	if err != nil {
		return nil, err
	}
	out := map[int64][]int64{}
	for _, e := range routingEdges(rows, groups, func(db.ListRoutingRuleTargetsRow) bool { return true }) {
		out[e.from] = append(out[e.from], e.to)
	}
	for _, exits := range out {
		slices.Sort(exits)
	}
	return out, nil
}

// useExits gives the exit of every edge of the rows keep takes its relay, and the source its
// key there (UseExit), on the caller's transaction, after the change was written: a chain the
// cascade does not allow refuses the change on field. The rules a relay takes for the traffic
// of other nodes are judged then over the transit graph, the relays just made included: the
// chains through each node whose transit rules the change touched, before it and after it.
func (r *Routing) useExits(ctx context.Context, q *db.Queries, field string, keep func(db.ListRoutingRuleTargetsRow) bool) error {
	rows, err := q.ListRoutingRuleTargets(ctx)
	if err != nil || !slices.ContainsFunc(rows, keep) {
		return err
	}
	groups, err := groupsByID(ctx, q)
	if err != nil {
		return err
	}
	for _, e := range routingEdges(rows, groups, keep) {
		if err := UseExit(ctx, q, e.from, e.to, r.now(), r.Host); err != nil {
			return chainErr(ctx, q, field, e, err)
		}
	}
	g, err := loadTransit(ctx, q)
	if err != nil {
		return err
	}
	judged := map[int64]bool{}
	for _, e := range g.ruleEdges(keep) {
		if judged[e.from] {
			continue
		}
		judged[e.from] = true
		if refused, err := g.checkThrough(e.from); err != nil {
			return chainErr(ctx, q, field, refused, err)
		}
	}
	return nil
}

// chainErr is the refusal of an edge the cascade does not take (UseExit,
// transitGraph.checkThrough), named "A → B" by the nodes' names; any other error is returned as
// it is.
func chainErr(ctx context.Context, q *db.Queries, field string, e nodeEdge, err error) error {
	var code string
	switch {
	case errors.Is(err, ErrExitSelf):
		code = codeExitSelf
	case errors.Is(err, ErrExitCycle):
		code = codeExitCycle
	case errors.Is(err, ErrExitLong):
		code = codeExitLong
	case errors.Is(err, ErrExitOff):
		code = codeExitOff
	case errors.Is(err, ErrNotFound):
		return routingErr(field, codeTargetMissing, e.to)
	case errors.Is(err, ErrNoPort):
		to, err := q.GetNode(ctx, e.to)
		if err != nil {
			return err
		}
		return routingErr(field, codeRelayNoPort, to.Name)
	default:
		return err
	}
	from, err := q.GetNode(ctx, e.from)
	if err != nil {
		return err
	}
	to, err := q.GetNode(ctx, e.to)
	if err != nil {
		return err
	}
	return routingErr(field, code, from.Name+" → "+to.Name)
}

// RoutingRefsToNode is what in the routing names node id: rules with it as their target and
// groups with it as a member. Its own assignments of profiles are not refs: they go with it.
func RoutingRefsToNode(ctx context.Context, q *db.Queries, nodeID int64) ([]RoutingRef, error) {
	return routingRefs(ctx, q, TargetNode, nodeID)
}

// routingRefs are the rules whose target is kind id and, for a node or an external proxy, the
// groups it is a member of.
func routingRefs(ctx context.Context, q *db.Queries, kind string, id int64) ([]RoutingRef, error) {
	rules, err := q.ListRoutingRulesNaming(ctx, db.ListRoutingRulesNamingParams{Kind: kind, TargetID: id})
	if err != nil {
		return nil, err
	}
	refs := []RoutingRef{}
	for _, rule := range rules {
		name := rule.Name
		if name == "" {
			name = "#" + strconv.FormatInt(rule.Sort, 10)
		}
		refs = append(refs, RoutingRef{Kind: refRule, ID: rule.ID, Name: rule.ProfileName + " / " + name})
	}
	if kind == TargetGroup {
		return refs, nil
	}
	groups, err := q.ListEgressGroups(ctx)
	if err != nil {
		return nil, err
	}
	want := member{kind: kind, id: id}.String()
	for _, row := range groups {
		g, err := groupView(row)
		if err != nil {
			return nil, err
		}
		if slices.Contains(g.Members, want) {
			refs = append(refs, RoutingRef{Kind: refGroup, ID: g.ID, Name: g.Name})
		}
	}
	return refs, nil
}
