package account

import (
	"errors"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
)

// reasonLinkLimit is what the contract calls model.ErrLinkLimit.
const reasonLinkLimit = "link_limit"

// ownReasons are the refusals of the subscriber that are no refusals of a purchase
// (model.Refusal).
var ownReasons = []error{model.ErrUnbindOff, model.ErrUnbindCooldown, model.ErrReissueOff, model.ErrReissueCooldown,
	model.ErrOwnerBusy, model.ErrOwnerDeclined, model.ErrPhotoUsed}

// Refused is err as an operation of the account answers it: 404 object_denied for ErrNotFound, 409
// account_refused with the reason in errors[0].value for a refusal of the subscriber, 503
// payment_unavailable for a payment provider that failed. Any other error, the panel's own, comes
// back as it is. The hint is English until the handler puts it into the reader's language.
func Refused(err error) error {
	if errors.Is(err, ErrNotFound) {
		p := v3auth.NewProblem(addonauth.CodeObjectDenied, spec.LangEn)
		p.Status, p.Title = http.StatusNotFound, http.StatusText(http.StatusNotFound)
		return p
	}
	if reason := reasonOf(err); reason != "" {
		p := v3auth.NewProblem(addonauth.CodeAccountRefused, spec.LangEn)
		p.Errors = []*huma.ErrorDetail{{Location: "reason", Message: string(addonauth.CodeAccountRefused), Value: reason}}
		return p
	}
	if errors.Is(err, billing.ErrProviderOff) {
		// Wrapped: the provider was asked and failed (model.Refusal tells the bare one).
		return v3auth.NewProblem(addonauth.CodePaymentUnavailable, spec.LangEn)
	}
	return err
}

// reasonOf is the reason of account_refused in errors.yaml for err, "" when it refuses nothing.
func reasonOf(err error) string {
	if code, known := model.Refusal(err); known {
		return code
	}
	if billing.PromoRefusal(err) != "" {
		return model.RefusalPromo
	}
	if errors.Is(err, model.ErrLinkLimit) {
		return reasonLinkLimit
	}
	for _, e := range ownReasons {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ""
}
