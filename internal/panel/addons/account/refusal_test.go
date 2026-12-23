package account_test

import (
	"errors"
	"fmt"
	"testing"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
	"mikan/internal/panel/promo"
)

func TestRefused(t *testing.T) {
	reasons := map[string]bool{}
	for _, v := range spec.Errors["account_refused"].Values {
		reasons[v.Name] = true
	}
	for _, c := range []struct {
		err    error
		status int
		code   string
		reason string
	}{
		{account.ErrNotFound, 404, "object_denied", ""},
		{model.ErrNotForSale, 409, "account_refused", "not_for_sale"},
		{fmt.Errorf("invoice: %w", model.ErrTooMany), 409, "account_refused", "too_many_invoices"},
		{model.ErrProviderOff, 409, "account_refused", "provider_off"},
		{fmt.Errorf("%w: kassa_unreachable", billing.ErrProviderOff), 503, "payment_unavailable", ""},
		{model.ErrReissueCooldown, 409, "account_refused", "reissue_cooldown"},
		{model.ErrUnbindOff, 409, "account_refused", "unbind_off"},
		{model.ErrLinkLimit, 409, "account_refused", "link_limit"},
		{model.ErrOwnerBusy, 409, "account_refused", "busy"},
		{model.ErrOwnerDeclined, 409, "account_refused", "declined"},
		{model.ErrPhotoUsed, 409, "account_refused", "photo_used"},
		{promo.ErrRefundUnsupported, 409, "account_refused", "promo_unavailable"},
	} {
		var p *v3auth.Problem
		if !errors.As(account.Refused(c.err), &p) {
			t.Errorf("%v is no refusal", c.err)
			continue
		}
		reason := ""
		if len(p.Errors) > 0 {
			reason, _ = p.Errors[0].Value.(string)
		}
		if p.Status != c.status || p.Detail != c.code || reason != c.reason || reason != "" && !reasons[reason] {
			t.Errorf("%v: %d %s %q", c.err, p.Status, p.Detail, reason)
		}
	}
	if broken := errors.New("the database is gone"); !errors.Is(account.Refused(broken), broken) || account.Refused(nil) != nil {
		t.Error("the panel's own failure is told as a refusal")
	}
}
