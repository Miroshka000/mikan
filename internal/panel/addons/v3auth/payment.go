package v3auth

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// PaymentPoint is the point of the payment adapters (§8.14, points.yaml): the installation that
// has it gets the payments lane of the inbox.
const PaymentPoint = "payment.provider"

// ProvidesPayments: a build of manifest is a payment adapter for an installation of tier: it
// contributes payment, and the contract gives the point to the tier. The check of the manifest
// refuses the contribution to another tier before an approval (tier_denied); what payments go by
// does not take that for granted. The panel took the manifest by manifest.Parse, so its keys are
// the contract's own, each once, and encoding/json reads them as Parse did.
func ProvidesPayments(manifest []byte, tier addonauth.Tier) (bool, error) {
	var m struct {
		Contributes struct {
			Payment *struct{} `json:"payment"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return false, fmt.Errorf("v3auth: what a manifest contributes: %w", err)
	}
	return m.Contributes.Payment != nil && slices.Contains(spec.Points[PaymentPoint].Tiers, spec.Tier(tier)), nil
}
