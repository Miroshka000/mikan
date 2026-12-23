package api

import (
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/domain"
)

// The grants of users:grant: the domain tells what each spends of the budgets of its body
// (domain/granted.go), here are the operations it does so for and its refusals as answers.

const scopeUsersGrant = "users:grant"

func init() {
	addonReckons("extend-user", "grant-traffic", "set-next-tariff", "clear-next-tariff", "set-user-pools", "grant-user-boost", "reset-user-traffic")
}

// addonGrantRefusal is the answer to a grant the domain does not take from an addon; any other
// error comes back as it is. A grant without an amount is 403 budget_exhausted: no window holds it.
func addonGrantRefusal(err error) error {
	var unbounded *domain.UnboundedError
	switch {
	case errors.Is(err, domain.ErrUserDisabled), errors.Is(err, domain.ErrNoTermEnd), errors.Is(err, domain.ErrPeriodTraffic):
		return huma.Error409Conflict(err.Error())
	case errors.As(err, &unbounded):
		return addonPastBudget("body."+unbounded.Field, grantBudget(unbounded.Budget))
	}
	return err
}

// grantBudget is the budget of users:grant counted in unit.
func grantBudget(unit action.Budget) string {
	for _, limit := range spec.Scopes[scopeUsersGrant].Limits {
		if spec.Budgets[limit.Name].Unit == string(unit) {
			return limit.Name
		}
	}
	return string(unit)
}
