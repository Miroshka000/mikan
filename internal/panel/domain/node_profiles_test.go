package domain

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// meantime is a node that, while it checks a profile's new inbound, lets someone else change
// the node (another admin, the CLI, the automatic moves): the network sits between the plan
// and its write.
type meantime struct {
	calls  int
	times  int // changes to make; the checks beyond it change nothing
	change func(ctx context.Context, req nodeapi.ValidateRequest) error
}

func (m *meantime) Validate(ctx context.Context, _ int64, req nodeapi.ValidateRequest) error {
	m.calls++
	if m.calls > m.times {
		return nil
	}
	return m.change(ctx, req)
}

func saveProfile(t *testing.T, st *store.Store, now time.Time, items ...ProfileItem) int64 {
	t.Helper()
	raw, err := EncodeProfileItems(items)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Q.CreateNodeProfile(context.Background(), db.CreateNodeProfileParams{Name: "p", Items: raw, CreatedAt: now.Unix(), UpdatedAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

// takePort adds an inbound of another protocol on the port the profile's check names.
func takePort(st *store.Store) func(ctx context.Context, req nodeapi.ValidateRequest) error {
	return func(ctx context.Context, req nodeapi.ValidateRequest) error {
		_, err := NewInbounds(st, nil, time.Now).Create(ctx, NewInbound{Preset: "mieru", Port: req.Inbound.Port})
		return err
	}
}

// A port taken while the node checks a profile's new inbound does not fail the node: the
// profile is planned again on what the node has now.
func TestApplyingAProfilePlansAgainOnAPortTakenMeanwhile(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	m := &meantime{times: 1}
	st, s := inbounds(t, &now, m)
	m.change = takePort(st)
	ctx := context.Background()

	res, err := ApplyNodeProfile(ctx, st, s, saveProfile(t, st, now, ProfileItem{Preset: "anytls"}), []int64{1}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Err != nil || res[0].Created != 1 {
		t.Fatalf("outcome: %+v", res)
	}
	if taken, added := find(t, s, 1, "mieru"), find(t, s, 1, "anytls"); added.Port == taken.Port {
		t.Fatalf("both on %s", added.Port)
	}
	if m.calls != 2 {
		t.Fatalf("the node checked %d times, want 2 (once more on the new plan)", m.calls)
	}
}

// Replace mode removes what no tariff holds on to, and the new inbounds take the ports of what
// goes. A tariff that comes to hold on to one of them meanwhile keeps it: the profile is
// planned again around it.
func TestApplyingAProfileKeepsAnInboundPinnedMeanwhile(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	m := &meantime{times: 1}
	st, s := inbounds(t, &now, m)
	ctx := context.Background()
	xhttp := find(t, s, 1, "vless-xhttp")
	m.change = func(ctx context.Context, _ nodeapi.ValidateRequest) error {
		tariffs, err := st.Q.ListTariffs(ctx)
		if err != nil {
			return err
		}
		if err := st.Q.SetTariffChosenServers(ctx, db.SetTariffChosenServersParams{ID: tariffs[0].ID, ChosenServers: 1}); err != nil {
			return err
		}
		return st.Q.AddTariffInbound(ctx, db.AddTariffInboundParams{TariffID: tariffs[0].ID, InboundID: xhttp.ID})
	}

	res, err := ApplyNodeProfile(ctx, st, s, saveProfile(t, st, now, ProfileItem{Preset: "vless_reality_xhttp", DisplayName: "New XHTTP"}), []int64{1}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Err != nil || res[0].Created != 1 || res[0].Removed != 3 {
		t.Fatalf("outcome: %+v", res)
	}
	kept, err := st.Q.GetInbound(ctx, xhttp.ID)
	if err != nil {
		t.Fatalf("the pinned inbound is gone: %v", err)
	}
	all, err := st.Q.ListNodeInbounds(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[1].DisplayName != "New XHTTP" || all[1].Port == kept.Port {
		t.Fatalf("the node has %+v", all)
	}
}

// The inbounds a profile replaces, and the default ones a node in manual mode clears, leave
// the server routing's rules that named them as a deleted inbound does.
func TestRemovedInboundsLeaveTheRoutingsRules(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	r := &Routing{Store: st, Now: func() time.Time { return now }}
	p, err := r.CreateProfile(ctx, RoutingProfileInput{Name: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	rule := func(ids ...int64) RoutingRule {
		t.Helper()
		x, err := r.CreateRule(ctx, p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{InboundIDs: ids}, TargetKind: TargetDirect})
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	cleared := rule(find(t, s, 1, "tuic").ID)
	if n, err := s.ClearDefaultInbounds(ctx, 1); err != nil || n == 0 {
		t.Fatalf("cleared %d: %v", n, err)
	}
	added, err := s.Create(ctx, NewInbound{Preset: "anytls"})
	if err != nil {
		t.Fatal(err)
	}
	replaced := rule(added.ID)
	res, err := ApplyNodeProfile(ctx, st, s, saveProfile(t, st, now, ProfileItem{Preset: "mieru"}), []int64{1}, true)
	if err != nil || len(res) != 1 || res[0].Err != nil || res[0].Removed != 1 {
		t.Fatalf("replaced: %+v %v", res, err)
	}
	got, err := r.GetProfile(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range got.Rules {
		if (x.ID == replaced.ID || x.ID == cleared.ID) && (x.Enabled || len(x.Match.InboundIDs) != 0) {
			t.Errorf("rule %d: enabled %v, inbounds %v", x.ID, x.Enabled, x.Match.InboundIDs)
		}
	}
}

// A tariff of chosen servers that keeps to two inbounds of the node is not left with none
// by a replace: the two go together, so the second is its last server and stays.
func TestReplacingAProfileLeavesEveryTariffAServer(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	tariffs, err := st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tid := tariffs[0].ID
	if err := st.Q.SetTariffChosenServers(ctx, db.SetTariffChosenServersParams{ID: tid, ChosenServers: 1}); err != nil {
		t.Fatal(err)
	}
	xhttp, hy := find(t, s, 1, "vless-xhttp"), find(t, s, 1, "hysteria2")
	for _, id := range []int64{xhttp.ID, hy.ID} {
		if err := st.Q.AddTariffInbound(ctx, db.AddTariffInboundParams{TariffID: tid, InboundID: id}); err != nil {
			t.Fatal(err)
		}
	}

	res, err := ApplyNodeProfile(ctx, st, s, saveProfile(t, st, now, ProfileItem{Preset: "anytls"}), []int64{1}, true)
	if err != nil || len(res) != 1 || res[0].Err != nil || res[0].Removed != 3 {
		t.Fatalf("outcome: %+v %v", res, err)
	}
	left, err := st.Q.ListTariffInbounds(ctx, tid)
	if err != nil || len(left) != 1 {
		t.Fatalf("the tariff keeps %v: %v", left, err)
	}
}

// A node whose inbounds keep changing under the checks gets nothing of the profile: it is
// refused, not written over what changed.
func TestApplyingAProfileGivesUpOnANodeThatKeepsChanging(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	m := &meantime{times: 100}
	st, s := inbounds(t, &now, m)
	m.change = takePort(st)
	ctx := context.Background()

	res, err := ApplyNodeProfile(ctx, st, s, saveProfile(t, st, now, ProfileItem{Preset: "anytls"}), []int64{1}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || !errors.Is(res[0].Err, ErrInboundChanged) || res[0].Created != 0 {
		t.Fatalf("outcome: %+v", res)
	}
	if m.calls != updateTries {
		t.Fatalf("checked %d times, want %d", m.calls, updateTries)
	}
	if _, err := s.Find(ctx, 1, "anytls"); !errors.Is(err, ErrUnknownInbound) {
		t.Fatalf("a refused profile was written: %v", err)
	}
}

// faultArmer is a node that arms a fault when it checks a profile's new inbound. The check
// comes after the plan's reads of the node and before its transaction, so an armed fault
// fails the transaction's look at the node and leaves the plan's alone.
type faultArmer struct{ armed bool }

func (a *faultArmer) Validate(context.Context, int64, nodeapi.ValidateRequest) error {
	a.armed = true
	return nil
}

// The database failing on the transaction's look at the node (its inbounds, and in replace
// mode the tariffs that keep to them) is the node's error: it gets nothing of the profile.
func TestApplyingAProfileFailsTheNodeOnTheDatabasesFailure(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	armer := &faultArmer{}
	st, s := inbounds(t, &now, armer)
	ctx := context.Background()
	id := saveProfile(t, st, now, ProfileItem{Preset: "anytls"})
	before, err := st.Q.ListNodeInbounds(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	broken := errors.New("the database fails")
	for _, c := range []struct {
		query   string
		replace bool
	}{
		{"-- name: ListNodeInbounds ", false},
		{"-- name: ListTariffInboundPins ", true},
	} {
		armer.armed = false
		faulty, err := storetest.WithFault(ctx, st, func(query string) error {
			if armer.armed && strings.HasPrefix(query, c.query) {
				return broken
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		res, err := ApplyNodeProfile(ctx, faulty, s, id, []int64{1}, c.replace)
		faulty.Close()
		if err != nil || len(res) != 1 || !errors.Is(res[0].Err, broken) || res[0].Created != 0 || res[0].Removed != 0 || res[0].Skipped != 0 {
			t.Fatalf("%s: %+v %v", c.query, res, err)
		}
		if after, err := st.Q.ListNodeInbounds(ctx, 1); err != nil || !slices.Equal(after, before) {
			t.Fatalf("%s: the node has %+v (%v)", c.query, after, err)
		}
	}
}
