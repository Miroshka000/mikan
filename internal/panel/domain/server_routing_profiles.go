package domain

import (
	"context"
	"database/sql"
	"errors"

	"mikan/internal/panel/store/db"
)

// ListProfiles are the profiles with their rules in order and their nodes.
func (r *Routing) ListProfiles(ctx context.Context) ([]RoutingProfile, error) {
	q := r.Store.Q
	rows, err := q.ListRoutingProfiles(ctx)
	if err != nil {
		return nil, err
	}
	rules, err := q.ListRoutingRules(ctx)
	if err != nil {
		return nil, err
	}
	assigned, err := q.ListNodeRoutingProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RoutingProfile, len(rows))
	at := make(map[int64]*RoutingProfile, len(rows))
	for i, row := range rows {
		out[i] = profileView(row)
		at[row.ID] = &out[i]
	}
	for _, row := range rules {
		rule, err := ruleView(row)
		if err != nil {
			return nil, err
		}
		if p := at[row.ProfileID]; p != nil {
			p.Rules = append(p.Rules, rule)
		}
	}
	for _, a := range assigned {
		if p := at[a.ProfileID]; p != nil {
			p.Nodes = append(p.Nodes, ProfileNode{NodeID: a.NodeID, Enabled: a.Enabled})
		}
	}
	return out, nil
}

func (r *Routing) GetProfile(ctx context.Context, id int64) (RoutingProfile, error) {
	return getProfile(ctx, r.Store.Q, id)
}

func getProfile(ctx context.Context, q *db.Queries, id int64) (RoutingProfile, error) {
	row, err := q.GetRoutingProfile(ctx, id)
	if err != nil {
		return RoutingProfile{}, notFound(err)
	}
	p := profileView(row)
	rules, err := q.ListProfileRoutingRules(ctx, id)
	if err != nil {
		return RoutingProfile{}, err
	}
	for _, row := range rules {
		rule, err := ruleView(row)
		if err != nil {
			return RoutingProfile{}, err
		}
		p.Rules = append(p.Rules, rule)
	}
	nodes, err := q.ListRoutingProfileNodes(ctx, id)
	for _, n := range nodes {
		p.Nodes = append(p.Nodes, ProfileNode{NodeID: n.NodeID, Enabled: n.Enabled})
	}
	return p, err
}

func (r *Routing) CreateProfile(ctx context.Context, in RoutingProfileInput) (RoutingProfile, error) {
	return r.saveProfile(ctx, 0, in)
}

func (r *Routing) UpdateProfile(ctx context.Context, id int64, in RoutingProfileInput) (RoutingProfile, error) {
	return r.saveProfile(ctx, id, in)
}

func (r *Routing) saveProfile(ctx context.Context, id int64, in RoutingProfileInput) (RoutingProfile, error) {
	name, err := routingName("name", in.Name, false)
	if err != nil {
		return RoutingProfile{}, err
	}
	description, err := routingNote("description", in.Description)
	if err != nil {
		return RoutingProfile{}, err
	}
	var out RoutingProfile
	err = r.Store.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListRoutingProfiles(ctx)
		if err != nil {
			return err
		}
		if _, err := claim(rows, id, name, MaxRoutingProfiles, func(p db.RoutingProfile) (int64, string) { return p.ID, p.Name }); err != nil {
			return err
		}
		at := r.now().Unix()
		if id == 0 {
			row, err := q.CreateRoutingProfile(ctx, db.CreateRoutingProfileParams{Name: name, Description: description, At: at})
			out = profileView(row)
			return nameConflict(err)
		}
		if _, err := q.UpdateRoutingProfile(ctx, db.UpdateRoutingProfileParams{ID: id, Name: name, Description: description, At: at}); err != nil {
			return nameConflict(err)
		}
		out, err = getProfile(ctx, q, id)
		return err
	})
	return out, err
}

// DeleteProfile deletes profile id with its rules: *RoutingInUseError while a node runs it.
func (r *Routing) DeleteProfile(ctx context.Context, id int64) error {
	return r.Store.Tx(ctx, func(q *db.Queries) error {
		nodes, err := q.ListRoutingProfileNodes(ctx, id)
		if err != nil {
			return err
		}
		if len(nodes) > 0 {
			refs := make([]RoutingRef, len(nodes))
			for i, n := range nodes {
				refs[i] = RoutingRef{Kind: refNode, ID: n.NodeID, Name: n.Name}
			}
			return &RoutingInUseError{Refs: refs}
		}
		n, err := q.DeleteRoutingProfile(ctx, id)
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// CreateRule adds a rule at the end of profile id's.
func (r *Routing) CreateRule(ctx context.Context, profileID int64, in RoutingRuleInput) (RoutingRule, error) {
	return r.saveRule(ctx, profileID, 0, in)
}

// UpdateRule replaces rule ruleID of profile profileID; ErrNotFound when the profile has no
// such rule.
func (r *Routing) UpdateRule(ctx context.Context, profileID, ruleID int64, in RoutingRuleInput) (RoutingRule, error) {
	return r.saveRule(ctx, profileID, ruleID, in)
}

func (r *Routing) DeleteRule(ctx context.Context, profileID, ruleID int64) error {
	return r.Store.Tx(ctx, func(q *db.Queries) error {
		n, err := q.DeleteRoutingRule(ctx, db.DeleteRoutingRuleParams{ID: ruleID, ProfileID: profileID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := q.RenumberProfileRoutingRules(ctx, profileID); err != nil {
			return err
		}
		return q.TouchRoutingProfile(ctx, db.TouchRoutingProfileParams{ID: profileID, At: r.now().Unix()})
	})
}

// ruleDraft is a rule as the admin gives it, checked but for what it names.
type ruleDraft struct {
	name, note string
	enabled    bool
	match      RuleMatch
	kind       string
	target     int64
}

// draftRule checks in. The geo bases are asked only for a rule that is on: one that is off
// may wait for its base.
func (r *Routing) draftRule(in RoutingRuleInput) (ruleDraft, error) {
	name, err := routingName("name", in.Name, true)
	if err != nil {
		return ruleDraft{}, err
	}
	note, err := routingNote("note", in.Note)
	if err != nil {
		return ruleDraft{}, err
	}
	m, err := canonMatch(in.Match)
	if err != nil {
		return ruleDraft{}, err
	}
	if err := checkTarget(in.TargetKind, in.TargetID); err != nil {
		return ruleDraft{}, err
	}
	if in.Enabled {
		if err := r.checkGeo(m); err != nil {
			return ruleDraft{}, err
		}
	}
	return ruleDraft{name: name, note: note, enabled: in.Enabled, match: m, kind: in.TargetKind, target: in.TargetID}, nil
}

// saveRule creates (ruleID 0) or replaces a rule of profile profileID. The nodes that run the
// profile get the relays of the rule's nodes, in the same transaction.
func (r *Routing) saveRule(ctx context.Context, profileID, ruleID int64, in RoutingRuleInput) (RoutingRule, error) {
	d, err := r.draftRule(in)
	if err != nil {
		return RoutingRule{}, err
	}
	var out RoutingRule
	err = r.Store.Tx(ctx, func(q *db.Queries) error {
		row, err := r.writeRule(ctx, q, profileID, ruleID, d)
		if err != nil {
			return err
		}
		if err := r.useExits(ctx, q, "target_id", func(t db.ListRoutingRuleTargetsRow) bool { return t.RuleID == row.ID }); err != nil {
			return err
		}
		if err := q.TouchRoutingProfile(ctx, db.TouchRoutingProfileParams{ID: profileID, At: row.UpdatedAt}); err != nil {
			return err
		}
		out, err = ruleView(row)
		return err
	})
	return out, err
}

func (r *Routing) writeRule(ctx context.Context, q *db.Queries, profileID, ruleID int64, d ruleDraft) (db.RoutingRule, error) {
	if err := checkRuleSlot(ctx, q, profileID, ruleID); err != nil {
		return db.RoutingRule{}, err
	}
	if err := checkMatchRefs(ctx, q, d.match); err != nil {
		return db.RoutingRule{}, err
	}
	if err := checkRuleTarget(ctx, q, d.kind, d.target); err != nil {
		return db.RoutingRule{}, err
	}
	match, at := mustJSON(d.match), r.now().Unix()
	if ruleID == 0 {
		return q.CreateRoutingRule(ctx, db.CreateRoutingRuleParams{ProfileID: profileID, Enabled: d.enabled, Name: d.name,
			MatchJson: match, TargetKind: d.kind, TargetID: targetID(d.target), Note: d.note, At: at})
	}
	return q.UpdateRoutingRule(ctx, db.UpdateRoutingRuleParams{ID: ruleID, ProfileID: profileID, Enabled: d.enabled, Name: d.name,
		MatchJson: match, TargetKind: d.kind, TargetID: targetID(d.target), Note: d.note, At: at})
}

// checkRuleSlot says whether the profile takes the rule: a new one while it has fewer than
// MaxProfileRules, one it has.
func checkRuleSlot(ctx context.Context, q *db.Queries, profileID, ruleID int64) error {
	if _, err := q.GetRoutingProfile(ctx, profileID); err != nil {
		return notFound(err)
	}
	if ruleID != 0 {
		_, err := q.GetRoutingRule(ctx, db.GetRoutingRuleParams{ID: ruleID, ProfileID: profileID})
		return notFound(err)
	}
	n, err := q.CountProfileRoutingRules(ctx, profileID)
	if err == nil && n >= MaxProfileRules {
		return routingErr("name", codeTooMany, MaxProfileRules)
	}
	return err
}

// checkMatchRefs refuses an inbound, a client, a server group or a tariff of m that is not
// there; the clients and the server groups are kept from going until the transaction ends.
func checkMatchRefs(ctx context.Context, q *db.Queries, m RuleMatch) error {
	found := map[string]func(context.Context, []int64) ([]int64, error){
		"match.inbound_ids": q.ListInboundIDs,
		"match.user_ids":    q.LockFilterUsers,
		"match.group_ids":   q.LockGroups,
		"match.tariff_ids":  q.ListTariffIDs,
	}
	for _, l := range matchIDLists(&m) {
		if len(*l.ids) == 0 {
			continue
		}
		got, err := found[l.field](ctx, *l.ids)
		if err != nil {
			return err
		}
		if id, missing := firstMissing(*l.ids, got); missing {
			return routingErr(l.field, l.code, id)
		}
	}
	return nil
}

// checkRuleTarget refuses a node, an external proxy or a group that is not there.
func checkRuleTarget(ctx context.Context, q *db.Queries, kind string, id int64) error {
	var err error
	switch kind {
	case TargetNode:
		_, err = q.GetNode(ctx, id)
	case TargetExt:
		_, err = q.GetEgressOutbound(ctx, id)
	case TargetGroup:
		_, err = q.GetEgressGroup(ctx, id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return routingErr("target_id", codeTargetMissing, id)
	}
	return err
}
