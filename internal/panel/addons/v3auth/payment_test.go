package v3auth_test

import (
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// A payment adapter is a build whose manifest contributes payment, of a tier the contract gives the
// point to: a manifest of another tier that got past the check of manifests is none.
func TestProvidesPayments(t *testing.T) {
	const adapter = `{"manifest": 3, "contributes": {"payment": {"currencies": ["RUB"], "api_hosts": ["api.pay.example"], "checkout_hosts": ["pay.example"]}}}`
	for _, c := range []struct {
		name, manifest string
		tier           addonauth.Tier
		want           bool
	}{
		{"an official adapter", adapter, addonauth.TierOfficial, true},
		{"an adapter of the community", adapter, addonauth.TierCommunity, false},
		{"an adapter of the admin's own", adapter, addonauth.TierLocal, false},
		{"an official addon with a page", `{"contributes": {"ui": {"bundle": "sha256:aa"}}}`, addonauth.TierOfficial, false},
		{"an official addon that contributes nothing", `{"manifest": 3}`, addonauth.TierOfficial, false},
	} {
		got, err := v3auth.ProvidesPayments([]byte(c.manifest), c.tier)
		if err != nil || got != c.want {
			t.Errorf("%s: %t, %v; want %t", c.name, got, err, c.want)
		}
	}
	if _, err := v3auth.ProvidesPayments([]byte(`{"contributes": `), addonauth.TierOfficial); err == nil {
		t.Error("a manifest that does not read says something of its build")
	}
}

// The point that makes an adapter is the one the contract gives the payments lane and the
// contribution payment.
func TestPaymentPointIsOfTheContract(t *testing.T) {
	if lane, contribution := spec.Lanes["payments"].Point, spec.Contributions["payment"].Point; lane != v3auth.PaymentPoint || contribution != lane {
		t.Errorf("the lane is of %q and the contribution of %q, the panel goes by %q", lane, contribution, v3auth.PaymentPoint)
	}
	if len(spec.Points[v3auth.PaymentPoint].Tiers) == 0 {
		t.Errorf("the contract has no tier for %s", v3auth.PaymentPoint)
	}
}
