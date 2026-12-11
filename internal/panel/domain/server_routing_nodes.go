package domain

import (
	"context"

	"mikan/internal/panel/store/db"
)

// NodeProfiles are the profiles node id runs, in order.
func (r *Routing) NodeProfiles(ctx context.Context, nodeID int64) ([]NodeProfile, error) {
	q := r.Store.Q
	if _, err := q.GetNode(ctx, nodeID); err != nil {
		return nil, notFound(err)
	}
	return nodeProfiles(ctx, q, nodeID)
}

func nodeProfiles(ctx context.Context, q *db.Queries, nodeID int64) ([]NodeProfile, error) {
	rows, err := q.ListRoutingProfilesOfNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]NodeProfile, len(rows))
	for i, row := range rows {
		out[i] = NodeProfile{ProfileID: row.ProfileID, Enabled: row.Enabled}
	}
	return out, nil
}

// SetNodeProfiles makes ps the profiles node id runs, in that order. The node gets its keys
// at the relays of the nodes its rules lead to, in the same transaction.
func (r *Routing) SetNodeProfiles(ctx context.Context, nodeID int64, ps []NodeProfile) ([]NodeProfile, error) {
	if err := checkNodeProfiles(ps); err != nil {
		return nil, err
	}
	var out []NodeProfile
	err := r.Store.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetNode(ctx, nodeID); err != nil {
			return notFound(err)
		}
		if err := writeNodeProfiles(ctx, q, nodeID, ps); err != nil {
			return err
		}
		if err := r.useExits(ctx, q, "profiles", func(t db.ListRoutingRuleTargetsRow) bool { return t.NodeID == nodeID }); err != nil {
			return err
		}
		var err error
		out, err = nodeProfiles(ctx, q, nodeID)
		return err
	})
	return out, err
}

// checkNodeProfiles refuses more than MaxNodeProfiles profiles and a profile named twice.
func checkNodeProfiles(ps []NodeProfile) error {
	if len(ps) > MaxNodeProfiles {
		return routingErr("profiles", codeTooMany, MaxNodeProfiles)
	}
	seen := make(map[int64]bool, len(ps))
	for _, p := range ps {
		if p.ProfileID < 1 {
			return routingErr("profiles", codeProfileMissing, p.ProfileID)
		}
		if seen[p.ProfileID] {
			return routingErr("profiles", codeProfileDuplicate, p.ProfileID)
		}
		seen[p.ProfileID] = true
	}
	return nil
}

// writeNodeProfiles replaces node id's profiles with ps, refusing one that is not there.
func writeNodeProfiles(ctx context.Context, q *db.Queries, nodeID int64, ps []NodeProfile) error {
	rows, err := q.ListRoutingProfiles(ctx)
	if err != nil {
		return err
	}
	have := idsOf(rows, func(p db.RoutingProfile) int64 { return p.ID })
	arg := db.AddNodeRoutingProfilesParams{NodeID: nodeID}
	for i, p := range ps {
		arg.ProfileIds = append(arg.ProfileIds, p.ProfileID)
		arg.Sorts = append(arg.Sorts, int64(i+1))
		arg.Enabled = append(arg.Enabled, p.Enabled)
	}
	if id, missing := firstMissing(arg.ProfileIds, have); missing {
		return routingErr("profiles", codeProfileMissing, id)
	}
	if err := q.DeleteNodeRoutingProfiles(ctx, nodeID); err != nil || len(ps) == 0 {
		return err
	}
	return q.AddNodeRoutingProfiles(ctx, arg)
}

// LoadNodeRouting reads the server's routing of node id (NodeRouting).
func LoadNodeRouting(ctx context.Context, q *db.Queries, nodeID int64) (NodeRouting, error) {
	out := NodeRouting{Rules: []NodeRule{}, Groups: map[int64]EgressGroup{}, Outbounds: map[int64]EgressOutboundSecret{}}
	rows, err := q.ListNodeRoutingRules(ctx, nodeID)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	exts, groups := map[int64]bool{}, map[int64]bool{}
	for _, row := range rows {
		m, err := ruleMatch(row.ID, row.MatchJson)
		if err != nil {
			return out, err
		}
		out.Rules = append(out.Rules, NodeRule{ID: row.ID, ProfileID: row.ProfileID, Match: m, TargetKind: row.TargetKind, TargetID: row.TargetID.Int64})
		switch row.TargetKind {
		case TargetExt:
			exts[row.TargetID.Int64] = true
		case TargetGroup:
			groups[row.TargetID.Int64] = true
		}
	}
	if err := loadReachedGroups(ctx, q, groups, &out, exts); err != nil {
		return out, err
	}
	return out, loadReachedOutbounds(ctx, q, exts, &out)
}

// loadReachedGroups puts the groups the rules name into out, and their external proxies into
// exts.
func loadReachedGroups(ctx context.Context, q *db.Queries, want map[int64]bool, out *NodeRouting, exts map[int64]bool) error {
	if len(want) == 0 {
		return nil
	}
	all, err := groupsByID(ctx, q)
	if err != nil {
		return err
	}
	for id := range want {
		g, ok := all[id]
		if !ok {
			continue
		}
		out.Groups[id] = g
		for _, s := range g.Members {
			if m, ok := parseMember(s); ok && m.kind == TargetExt {
				exts[m.id] = true
			}
		}
	}
	return nil
}

// loadReachedOutbounds puts the external proxies of want into out, with their secrets.
func loadReachedOutbounds(ctx context.Context, q *db.Queries, want map[int64]bool, out *NodeRouting) error {
	if len(want) == 0 {
		return nil
	}
	rows, err := q.ListEgressOutbounds(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if !want[row.ID] {
			continue
		}
		o, err := outboundSecret(row)
		if err != nil {
			return err
		}
		out.Outbounds[row.ID] = o
	}
	return nil
}
