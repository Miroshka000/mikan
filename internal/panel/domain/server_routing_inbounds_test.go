package domain

import (
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
)

// An inbound that goes leaves the rules that named it: the others of a rule's list stay, in
// their order, with the rest of the match. A rule left with none is switched off, not made
// a rule for every inbound; a rule that never named it is not touched.
func TestDroppedInboundLeavesTheRules(t *testing.T) {
	k := newRoutingKit(t)
	ins, err := k.st.Q.ListInbounds(k.ctx)
	if err != nil || len(ins) < 3 {
		t.Fatalf("the seeded inbounds: %d %v", len(ins), err)
	}
	a, b, c := ins[0].ID, ins[1].ID, ins[2].ID
	p := k.profile("Main")
	rule := func(on bool, m RuleMatch) RoutingRule {
		return k.rule(p.ID, RoutingRuleInput{Enabled: on, Match: m, TargetKind: TargetDirect})
	}
	alone := rule(true, RuleMatch{InboundIDs: []int64{a}, DstPorts: []string{"443"}})
	shared := rule(true, RuleMatch{InboundIDs: []int64{c, a, b}})
	off := rule(false, RuleMatch{InboundIDs: []int64{a, b}})
	other := rule(true, RuleMatch{InboundIDs: []int64{b}})
	noList := rule(true, RuleMatch{Network: "udp"})

	k.now = k.now.Add(time.Hour)
	var changed []int64
	if err := k.st.Tx(k.ctx, func(q *db.Queries) error {
		var err error
		changed, err = DropRoutingInbounds(k.ctx, q, []int64{a}, k.now.Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if want := []int64{alone.ID, shared.ID, off.ID}; !slices.Equal(changed, want) {
		t.Fatalf("changed %v, want %v", changed, want)
	}
	got, err := k.r.GetProfile(k.ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]RoutingRule{}
	for _, r := range got.Rules {
		byID[r.ID] = r
	}
	for _, w := range []struct {
		was     RoutingRule
		on      bool
		ids     []int64
		touched bool
	}{
		{alone, false, nil, true},
		{shared, true, []int64{c, b}, true},
		{off, false, []int64{b}, true},
		{other, true, []int64{b}, false},
		{noList, true, nil, false},
	} {
		r := byID[w.was.ID]
		if r.Enabled != w.on || !slices.Equal(r.Match.InboundIDs, w.ids) || (r.UpdatedAt != w.was.UpdatedAt) != w.touched {
			t.Errorf("rule %d: enabled %v, inbounds %v, updated at %d; want %v, %v, touched %v", r.ID, r.Enabled, r.Match.InboundIDs, r.UpdatedAt, w.on, w.ids, w.touched)
		}
	}
	if m := byID[alone.ID].Match; !slices.Equal(m.DstPorts, []string{"443"}) {
		t.Fatalf("the rest of the match went too: %+v", m)
	}
	if got.UpdatedAt != k.now.Unix() {
		t.Fatalf("the profile is not changed: %d", got.UpdatedAt)
	}
	none, err := DropRoutingInbounds(k.ctx, k.st.Q, []int64{a}, k.now.Unix())
	if err != nil || len(none) != 0 {
		t.Fatalf("a second time: %v %v", none, err)
	}
}
