package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// ruleOf is rule id of profile p as the page reads it.
func (f *routingFixture) ruleOf(p, id int64) domain.RoutingRule {
	f.t.Helper()
	var all []domain.RoutingProfile
	f.ok(http.MethodGet, profilesPath, nil, http.StatusOK, &all)
	for _, got := range all {
		if i := slices.IndexFunc(got.Rules, func(r domain.RoutingRule) bool { return r.ID == id }); got.ID == p && i >= 0 {
			return got.Rules[i]
		}
	}
	f.t.Fatalf("profile %d has no rule %d", p, id)
	return domain.RoutingRule{}
}

// A deleted inbound leaves the routing's rules: a rule that named others keeps them and can
// be saved again, one that named only it is switched off rather than made a rule for every
// inbound. The answer to the deletion stays as it was; the nodes take the rules anew.
func TestDeletingAnInboundLeavesTheRoutingsRules(t *testing.T) {
	f := newRoutingFixture(t)
	ins, err := f.st.ListNodeInbounds(context.Background(), 1)
	if err != nil || len(ins) < 2 {
		t.Fatalf("the seeded inbounds: %d %v", len(ins), err)
	}
	a, b := ins[0].ID, ins[1].ID
	p := f.newProfile("EU")
	only := f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{"inbound_ids": []int64{a}}, "target_kind": "direct"})
	both := f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{"inbound_ids": []int64{b, a}}, "target_kind": "direct"})
	told := *f.changed

	if code, body := f.call(http.MethodDelete, "/api/v1/inbounds/"+strconv.FormatInt(a, 10), nil); code != http.StatusNoContent || body != "" {
		t.Fatalf("delete: %d %q", code, body)
	}
	if r := f.ruleOf(p.ID, only.ID); r.Enabled || len(r.Match.InboundIDs) != 0 {
		t.Fatalf("the rule of the deleted inbound alone: enabled %v, inbounds %v", r.Enabled, r.Match.InboundIDs)
	}
	r := f.ruleOf(p.ID, both.ID)
	if !r.Enabled || !slices.Equal(r.Match.InboundIDs, []int64{b}) {
		t.Fatalf("the rule of two: enabled %v, inbounds %v", r.Enabled, r.Match.InboundIDs)
	}
	f.ok(http.MethodPatch, pathOf(rulesPath(p.ID), both.ID), ruleBody(r), http.StatusOK, nil)
	if *f.changed == told {
		t.Fatal("the nodes were not told")
	}
}

// A deleted node takes its inbounds along: the routing's rules let go of them too.
func TestDeletingANodeLeavesTheRoutingsRules(t *testing.T) {
	f := newRoutingFixture(t)
	ctx := context.Background()
	in, err := f.st.CreateInbound(ctx, db.CreateInboundParams{NodeID: 3, Name: "tuic", Preset: "tuic_v5", Port: "8443", Config: "type: tuic\n", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	p := f.newProfile("EU")
	r := f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{"inbound_ids": []int64{in.ID}}, "target_kind": "direct"})

	f.ok(http.MethodDelete, "/api/v1/nodes/3", nil, http.StatusNoContent, nil)
	if got := f.ruleOf(p.ID, r.ID); got.Enabled || len(got.Match.InboundIDs) != 0 {
		t.Fatalf("the rule of the node's inbound: enabled %v, inbounds %v", got.Enabled, got.Match.InboundIDs)
	}
}

// ruleBody is r as the page sends it back to save.
func ruleBody(r domain.RoutingRule) map[string]any {
	return map[string]any{"enabled": r.Enabled, "name": r.Name, "match": r.Match, "target_kind": r.TargetKind, "note": r.Note}
}
