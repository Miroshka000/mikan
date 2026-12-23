package model

import (
	"testing"

	addonspec "mikan/spec/addons"
)

// A bot tells each refusal in its own words, so every reason the panel refuses the subscriber for
// is one of account_refused in the contract of the addons (§6.6).
func TestRefusalsAreInTheAddonContract(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	reasons := c.Errors.Errors.Items["account_refused"].Values
	for _, err := range append([]error{ErrPromo, ErrProviderOff, ErrUnbindOff, ErrUnbindCooldown, ErrReissueOff, ErrReissueCooldown, ErrOwnerBusy, ErrOwnerDeclined}, refusals...) {
		if _, ok := reasons.Get(err.Error()); !ok {
			t.Errorf("errors.yaml account_refused has no %s", err)
		}
	}
}
