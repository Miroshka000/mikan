package domain

import (
	"context"
	"database/sql"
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

// DropRoutingNode takes node id out of the server's routing on the transaction that deletes
// it, when the admin asks for it rather than for the refusal RoutingRefsToNode names: the
// groups lose it from their members, and a rule left with no way out is switched off, one
// whose target is the node or a group it was the last member of. A rule of the node gets
// reject for its target too, so that it fails closed when it is switched on again before it
// gets another way out. What it changed comes back as RoutingRefsToNode names it.
func DropRoutingNode(ctx context.Context, q *db.Queries, id, at int64) ([]RoutingRef, error) {
	refs, emptied, err := dropGroupMember(ctx, q, member{kind: TargetNode, id: id}.String(), at)
	if err != nil {
		return nil, err
	}
	rules, err := switchOffNodeRules(ctx, q, id, emptied, at)
	if err != nil {
		return nil, err
	}
	return append(refs, rules...), nil
}

// dropGroupMember takes member gone out of every group that has it. It returns the groups it
// changed and, of them, the ones it left with no member.
func dropGroupMember(ctx context.Context, q *db.Queries, gone string, at int64) ([]RoutingRef, map[int64]bool, error) {
	groups, err := q.ListEgressGroups(ctx)
	if err != nil {
		return nil, nil, err
	}
	refs := []RoutingRef{}
	emptied := map[int64]bool{}
	for _, row := range groups {
		g, err := groupView(row)
		if err != nil {
			return nil, nil, err
		}
		kept := slices.DeleteFunc(slices.Clone(g.Members), func(m string) bool { return m == gone })
		if len(kept) == len(g.Members) {
			continue
		}
		if _, err := q.UpdateEgressGroup(ctx, db.UpdateEgressGroupParams{ID: row.ID, Name: row.Name, Strategy: row.Strategy,
			MembersJson: mustJSON(kept), TestUrl: row.TestUrl, IntervalSec: row.IntervalSec, ToleranceMs: row.ToleranceMs,
			LbStrategy: row.LbStrategy, Enabled: row.Enabled, At: at}); err != nil {
			return nil, nil, err
		}
		emptied[row.ID] = len(kept) == 0
		refs = append(refs, RoutingRef{Kind: refGroup, ID: row.ID, Name: row.Name})
	}
	return refs, emptied, nil
}

// switchOffNodeRules switches off the rules that node id's going leaves with no way out: its
// own, which get reject for their target, and the switched-on ones of a group in emptied.
func switchOffNodeRules(ctx context.Context, q *db.Queries, id int64, emptied map[int64]bool, at int64) ([]RoutingRef, error) {
	profiles, err := q.ListRoutingProfiles(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(profiles))
	for _, p := range profiles {
		names[p.ID] = p.Name
	}
	rules, err := q.ListRoutingRules(ctx)
	if err != nil {
		return nil, err
	}
	refs := []RoutingRef{}
	for _, r := range rules {
		toNode := r.TargetKind == TargetNode && r.TargetID.Int64 == id
		if !toNode && !(r.Enabled && r.TargetKind == TargetGroup && emptied[r.TargetID.Int64]) {
			continue
		}
		in := db.UpdateRoutingRuleParams{ID: r.ID, ProfileID: r.ProfileID, Enabled: false, Name: r.Name, MatchJson: r.MatchJson,
			TargetKind: r.TargetKind, TargetID: r.TargetID, Note: r.Note, At: at}
		if toNode {
			in.TargetKind, in.TargetID = TargetReject, sql.NullInt64{}
		}
		if _, err := q.UpdateRoutingRule(ctx, in); err != nil {
			return nil, err
		}
		if err := q.TouchRoutingProfile(ctx, db.TouchRoutingProfileParams{ID: r.ProfileID, At: at}); err != nil {
			return nil, err
		}
		refs = append(refs, ruleRef(r.ID, names[r.ProfileID], r.Name, r.Sort))
	}
	return refs, nil
}

// ruleRef is a rule as a RoutingRef names it: its profile's name and its own, or its number
// when it has none.
func ruleRef(id int64, profile, name string, sort int64) RoutingRef {
	if name == "" {
		name = "#" + strconv.FormatInt(sort, 10)
	}
	return RoutingRef{Kind: refRule, ID: id, Name: profile + " / " + name}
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
		refs = append(refs, ruleRef(rule.ID, rule.ProfileName, rule.Name, rule.Sort))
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
