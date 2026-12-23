package api

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// What the promo code handlers hold an addon to beyond the operation's scope
// (operations/catalog.yaml): the scopes, and the caps of promo:write (budgets.yaml).
const (
	scopePromoRead       = "promo:read"
	scopePromoWrite      = "promo:write"
	budgetDiscountPctMax = "discount_pct_max"
	budgetUsesPerCodeMax = "uses_per_code_max"
	// promoPercent is the one type of code an addon may make give its discount: no cap bounds
	// the others, fixed being up to the whole price, days and traffic past users:grant's
	// budgets.
	promoPercent = "percent"
)

func init() {
	addonReckons("create-promocode", "update-promocode")
}

// addonRedemptionSearch refuses an addon a search of the redemptions that would tell what the
// answer leaves out: by a client's id or Telegram id when its promo:read does not open pii, as a
// hit or a miss would say whether that account is a client; by a part of the code always, as whoever
// knows a code may use it, and a search a letter at a time finds it whole. The refusal goes by the
// query's shape, never by what it would find.
func addonRedemptionSearch(ctx context.Context, q string) error {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok || q == "" || isAccountQuery(q) && slices.Contains(p.Grant[scopePromoRead].Fields, addonauth.ClassPII) {
		return nil
	}
	return addonProblem(addonauth.CodeScopeDenied, &huma.ErrorDetail{Location: "query.q", Message: string(addonauth.CodeScopeDenied), Value: scopePromoRead})
}

// isAccountQuery: q may be a client's id or Telegram id whole, which the search compares
// user_id and tg_id with as text: ASCII digits after an optional minus.
func isAccountQuery(q string) bool {
	digits := strings.TrimPrefix(q, "-")
	return digits != "" && strings.Trim(digits, "0123456789") == ""
}

// addonEnableWithinCaps refuses an addon to switch on a code past the caps of promo:write. A
// code switched on gives its discount, so the caps a code the addon creates is held to hold
// for any code it switches on, the admin's too. The code is read on q's transaction, the
// one of the switch, so it cannot change between the check and the switch; the admin, a key
// and an operator switch with no read.
func addonEnableWithinCaps(ctx context.Context, q *db.Queries, id int64) error {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil
	}
	code, err := q.GetPromoCode(ctx, id)
	if err != nil {
		return err
	}
	if code.Deleted != 0 {
		return sql.ErrNoRows
	}
	if budget := promoCapPassed(p.Grant[scopePromoWrite].Limits, code); budget != "" {
		return addonPastBudget("body.enabled", budget)
	}
	return nil
}

// addonCodeWithinCaps refuses an addon to write code past the caps of promo:write, switched on or
// off alike. It is called in the transaction that writes the code: that code is what is checked, and
// the action is told as checked, as a cap is spent by nothing (action.Checked).
func addonCodeWithinCaps(ctx context.Context, code db.PromoCode) error {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil
	}
	budget := promoCapPassed(p.Grant[scopePromoWrite].Limits, code)
	switch {
	case budget == "":
		action.Checked(ctx)
		return nil
	case code.Type != promoPercent:
		return addonPastBudget("body.type", budget)
	case budget == budgetUsesPerCodeMax:
		return addonPastBudget("body.max_uses", budget)
	}
	return addonPastBudget("body.value", budget)
}

// promoCapPassed is the cap of promo:write code is past, "" when none: a percent discount up
// to discount_pct_max with max_uses set and up to uses_per_code_max, as create-promocode
// holds an addon's code to. A cap the admin left at zero lets no code through.
func promoCapPassed(limits map[string]int64, code db.PromoCode) string {
	switch {
	case code.Type != promoPercent || code.Value > limits[budgetDiscountPctMax]:
		return budgetDiscountPctMax
	case !code.MaxUses.Valid || code.MaxUses.Int64 > limits[budgetUsesPerCodeMax]:
		return budgetUsesPerCodeMax
	}
	return ""
}
