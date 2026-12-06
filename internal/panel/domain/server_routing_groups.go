package domain

import (
	"context"
	"errors"

	"mikan/internal/panel/store/db"
)

// errGroupSettings: a group's strategy or checks the API's own bounds keep out.
var errGroupSettings = errors.New("routing: a group's strategy, interval or tolerance is out of range")

func (r *Routing) ListGroups(ctx context.Context) ([]EgressGroup, error) {
	rows, err := r.Store.Q.ListEgressGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]EgressGroup, 0, len(rows))
	for _, row := range rows {
		g, err := groupView(row)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (r *Routing) CreateGroup(ctx context.Context, in EgressGroupInput) (EgressGroup, error) {
	return r.saveGroup(ctx, 0, in)
}

func (r *Routing) UpdateGroup(ctx context.Context, id int64, in EgressGroupInput) (EgressGroup, error) {
	return r.saveGroup(ctx, id, in)
}

// DeleteGroup deletes group id: *RoutingInUseError while a rule names it.
func (r *Routing) DeleteGroup(ctx context.Context, id int64) error {
	return r.Store.Tx(ctx, func(q *db.Queries) error {
		refs, err := routingRefs(ctx, q, TargetGroup, id)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			return &RoutingInUseError{Refs: refs}
		}
		n, err := q.DeleteEgressGroup(ctx, id)
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// groupDraft is a group as the admin gives it, checked but for what it names.
type groupDraft struct {
	name                string
	strategy, lb        string
	interval, tolerance int
	members             []member
	testURL             string
	enabled             bool
}

// draftGroup checks in; the test URL's host, a name, is looked up here, before any
// transaction.
func (r *Routing) draftGroup(ctx context.Context, in EgressGroupInput) (groupDraft, error) {
	name, err := routingName("name", in.Name, false)
	if err != nil {
		return groupDraft{}, err
	}
	strategy, lb, interval, tolerance, ok := groupSettings(in)
	if !ok {
		return groupDraft{}, errGroupSettings
	}
	members, err := parseMembers(in.Members)
	if err != nil {
		return groupDraft{}, err
	}
	testURL, err := r.testURL(ctx, in.TestURL)
	if err != nil {
		return groupDraft{}, err
	}
	return groupDraft{name: name, strategy: strategy, lb: lb, interval: interval, tolerance: tolerance, members: members,
		testURL: testURL, enabled: in.Enabled}, nil
}

// saveGroup creates (id 0) or replaces group id. The nodes whose rules lead to the group get
// the relays of its node members, in the same transaction.
func (r *Routing) saveGroup(ctx context.Context, id int64, in EgressGroupInput) (EgressGroup, error) {
	d, err := r.draftGroup(ctx, in)
	if err != nil {
		return EgressGroup{}, err
	}
	var out EgressGroup
	err = r.Store.Tx(ctx, func(q *db.Queries) error {
		row, err := r.writeGroup(ctx, q, id, d)
		if err != nil {
			return err
		}
		if err := r.useExits(ctx, q, "members", func(t db.ListRoutingRuleTargetsRow) bool {
			return t.TargetKind == TargetGroup && t.TargetID == row.ID
		}); err != nil {
			return err
		}
		out, err = groupView(row)
		return err
	})
	return out, err
}

func (r *Routing) writeGroup(ctx context.Context, q *db.Queries, id int64, d groupDraft) (db.EgressGroup, error) {
	rows, err := q.ListEgressGroups(ctx)
	if err != nil {
		return db.EgressGroup{}, err
	}
	if _, err := claim(rows, id, d.name, MaxEgressGroups, func(g db.EgressGroup) (int64, string) { return g.ID, g.Name }); err != nil {
		return db.EgressGroup{}, err
	}
	if err := checkMembers(ctx, q, d.members); err != nil {
		return db.EgressGroup{}, err
	}
	members, at := mustJSON(memberStrings(d.members)), r.now().Unix()
	var row db.EgressGroup
	if id == 0 {
		row, err = q.CreateEgressGroup(ctx, db.CreateEgressGroupParams{Name: d.name, Strategy: d.strategy, MembersJson: members,
			TestUrl: d.testURL, IntervalSec: int32(d.interval), ToleranceMs: int32(d.tolerance), LbStrategy: d.lb,
			Enabled: d.enabled, At: at})
	} else {
		row, err = q.UpdateEgressGroup(ctx, db.UpdateEgressGroupParams{ID: id, Name: d.name, Strategy: d.strategy, MembersJson: members,
			TestUrl: d.testURL, IntervalSec: int32(d.interval), ToleranceMs: int32(d.tolerance), LbStrategy: d.lb,
			Enabled: d.enabled, At: at})
	}
	return row, nameConflict(err)
}

// checkMembers refuses a member node or external proxy that is not there.
func checkMembers(ctx context.Context, q *db.Queries, ms []member) error {
	want := map[string][]int64{}
	for _, m := range ms {
		if m.id != 0 {
			want[m.kind] = append(want[m.kind], m.id)
		}
	}
	for _, kind := range []string{TargetNode, TargetExt} {
		if len(want[kind]) == 0 {
			continue
		}
		have, err := existingIDs(ctx, q, kind)
		if err != nil {
			return err
		}
		if id, missing := firstMissing(want[kind], have); missing {
			return routingErr("members", codeGroupMember, member{kind: kind, id: id}.String())
		}
	}
	return nil
}

// existingIDs are the ids of every node or external proxy: both tables are small.
func existingIDs(ctx context.Context, q *db.Queries, kind string) ([]int64, error) {
	if kind == TargetExt {
		rows, err := q.ListEgressOutbounds(ctx)
		return idsOf(rows, func(o db.EgressOutbound) int64 { return o.ID }), err
	}
	rows, err := q.ListNodes(ctx)
	return idsOf(rows, func(n db.Node) int64 { return n.ID }), err
}

func idsOf[T any](rows []T, of func(T) int64) []int64 {
	out := make([]int64, len(rows))
	for i, row := range rows {
		out[i] = of(row)
	}
	return out
}
