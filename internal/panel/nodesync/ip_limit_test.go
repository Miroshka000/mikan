package nodesync

import (
	"context"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
)

func TestPoliciesSeparateIPLimit(t *testing.T) {
	s, _, st, users, _ := setup(t)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	tr := tariffs[1]

	if _, err := st.DB.ExecContext(ctx, "UPDATE tariffs SET device_limit = 3, ip_limit = 5 WHERE id = $1", tr.ID); err != nil {
		t.Fatal(err)
	}
	u, err := users.Create(ctx, domain.CreateInput{Name: "ipuser", TariffID: tr.ID})
	if err != nil {
		t.Fatal(err)
	}

	policyOf := func() nodeapi.Policy {
		t.Helper()
		s.m.changes.Add(1)
		snap, err := s.m.snapshot(ctx, s.id)
		if err != nil {
			t.Fatal(err)
		}
		defer s.m.unpin(s.id)
		_, ps, owners, _ := s.policiesFrom(snap)
		for _, p := range ps {
			if owners[p.Slot] == u.ID {
				return p
			}
		}
		t.Fatal("user policy not found")
		return nodeapi.Policy{}
	}

	// Bound mode: Policy.DeviceLimit carries ip_limit (5), not device_limit (3).
	if p := policyOf(); p.DeviceLimit != 5 {
		t.Fatalf("bound ip_limit expected 5, got %d", p.DeviceLimit)
	}

	// Clearing ip_limit in bound mode sends DeviceLimit=0 (HWID-only).
	if _, err := users.Update(ctx, u.ID, domain.Patch{ClearIPLimit: true}); err != nil {
		t.Fatal(err)
	}
	if p := policyOf(); p.DeviceLimit != 0 {
		t.Fatalf("bound ip_limit=NULL expected 0, got %d", p.DeviceLimit)
	}

	// Online mode uses device_limit (3).
	online := domain.DeviceModeOnline
	if _, err := users.Update(ctx, u.ID, domain.Patch{DeviceMode: &online}); err != nil {
		t.Fatal(err)
	}
	if p := policyOf(); p.DeviceLimit != 3 {
		t.Fatalf("online mode expected device_limit=3, got %d", p.DeviceLimit)
	}
}
