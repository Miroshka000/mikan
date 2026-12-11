package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The routing's rows as the pages and the nodes' sync see them. Their JSON columns are
// written by the panel alone: one that does not read is an error, never an empty value.

func outboundView(o db.EgressOutbound) (EgressOutbound, error) {
	var cfg nodeapi.ExtSettings
	if err := json.Unmarshal([]byte(o.ConfigJson), &cfg); err != nil {
		return EgressOutbound{}, fmt.Errorf("external proxy %d: config: %w", o.ID, err)
	}
	return EgressOutbound{ID: o.ID, Name: o.Name, Type: o.Type, Server: o.Server, Port: int(o.Port), IPVersion: o.IpVersion,
		Config: cfg, HasSecret: o.Secret != "", Enabled: o.Enabled, Note: o.Note, CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt}, nil
}

func outboundSecret(o db.EgressOutbound) (EgressOutboundSecret, error) {
	v, err := outboundView(o)
	return EgressOutboundSecret{EgressOutbound: v, Secret: o.Secret}, err
}

func groupView(g db.EgressGroup) (EgressGroup, error) {
	members := []string{}
	if err := json.Unmarshal([]byte(g.MembersJson), &members); err != nil {
		return EgressGroup{}, fmt.Errorf("group %d: members: %w", g.ID, err)
	}
	return EgressGroup{ID: g.ID, Name: g.Name, Strategy: g.Strategy, Members: members, TestURL: g.TestUrl,
		IntervalSec: int(g.IntervalSec), ToleranceMs: int(g.ToleranceMs), LBStrategy: g.LbStrategy, Enabled: g.Enabled,
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}, nil
}

// ruleMatch reads the match of rule id as the database keeps it (match_json).
func ruleMatch(id int64, raw string) (RuleMatch, error) {
	var m RuleMatch
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return RuleMatch{}, fmt.Errorf("routing rule %d: match: %w", id, err)
	}
	return m, nil
}

func ruleView(r db.RoutingRule) (RoutingRule, error) {
	m, err := ruleMatch(r.ID, r.MatchJson)
	return RoutingRule{ID: r.ID, ProfileID: r.ProfileID, Sort: r.Sort, Enabled: r.Enabled, Name: r.Name, Match: m,
		TargetKind: r.TargetKind, TargetID: r.TargetID.Int64, Note: r.Note, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}, err
}

func profileView(p db.RoutingProfile) RoutingProfile {
	return RoutingProfile{ID: p.ID, Name: p.Name, Description: p.Description, Rules: []RoutingRule{}, Nodes: []ProfileNode{},
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

// groupsByID reads every group, by id.
func groupsByID(ctx context.Context, q *db.Queries) (map[int64]EgressGroup, error) {
	rows, err := q.ListEgressGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]EgressGroup, len(rows))
	for _, row := range rows {
		g, err := groupView(row)
		if err != nil {
			return nil, err
		}
		out[g.ID] = g
	}
	return out, nil
}

// nameConflict is the refusal of a name a concurrent save took between the check and the
// write; any other error passes as it is.
func nameConflict(err error) error {
	if store.IsUnique(err) {
		return routingErr("name", codeNameTaken, nil)
	}
	return err
}

// notFound turns a row that is not there into ErrNotFound.
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// targetID is a rule's target id as the database keeps it: none for a way out of the node
// itself.
func targetID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err) // the routing's own types of strings, numbers and booleans
	}
	return string(raw)
}
