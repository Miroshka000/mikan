package spec

import (
	"maps"
	"slices"
)

// Kinds of budget without a number of their own: the admin picks an allowlist's values and a
// range's bounds in the consent window (§4.8).
const (
	budgetAllowlist = "allowlist"
	budgetRange     = "range"
)

// unitBytes is the unit of the budgets a manifest may ask, and the consent shows, as a size, and
// unitMoney of those of money: the minor units of a currency.
const (
	unitBytes = "bytes"
	unitMoney = "minor_currency"
)

// installBudgets of budgets.yaml bind every installation rather than a scope (§4.6): its
// request rates; BudgetEgress binds one with a host to go to. KV is not here: its quota is the
// panel's setting addons.kv_limit_mib for every addon (addonkv.LimitMiB).
var installBudgets = []string{"rps", "mutations"}

// BudgetEgress is the budget of the bytes an installation sends out and gets in a UTC day.
const BudgetEgress = "egress_mib_per_day"

// WithDefaults is p with the number of every budget of its scope that binds the tier: the one
// p asks, else the default of scopes.yaml, else that of budgets.yaml for the tier. A grant
// keeps these numbers, as decideBudget closes an operation without one (§4.6). A scope's max
// bounds what may be asked and is never a number given without the admin's choice. Lists and
// ranges get nothing: without the admin's pick they stay empty and allow nothing (§4.8).
func WithDefaults(p Permission, tier Tier) Permission {
	out := p
	out.Limits = maps.Clone(p.Limits)
	for _, l := range Scopes[p.Scope].Limits {
		if _, asked := out.Limits[l.Name]; asked || !limitBinds(l, tier) {
			continue
		}
		n, ok := scopeLimitDefault(l, tier)
		if !ok {
			continue
		}
		if out.Limits == nil {
			out.Limits = map[string]int64{}
		}
		out.Limits[l.Name] = n
	}
	return out
}

// BudgetDefault is the default of a budget of budgets.yaml for the tier, false for a budget
// without one: an allowlist, a range, a tier its default by tier leaves out (§4.6).
func BudgetDefault(name string, tier Tier) (int64, bool) {
	b, ok := Budgets[name]
	if !ok || b.Kind == budgetAllowlist || b.Kind == budgetRange {
		return 0, false
	}
	if n, ok := b.DefaultByTier[tier]; ok {
		return n, true
	}
	return b.Default.N, b.Default.Set
}

// InstallBudgets are the numbers of the budgets that bind the whole installation for the
// tier, with their defaults (§4.6): the request rates always, egress with a host to go to, and
// those of the points its contributions run that are no scope's, a point no path declares
// with the point it requires. A payment adapter gets the most egress there is: the panel polls each
// unpaid invoice for a day, so by the default a few buyers' invoices would stop every payment.
func InstallBudgets(g Grant, tier Tier) map[string]int64 {
	names := slices.Clone(installBudgets)
	if len(g.Egress) > 0 || len(g.Payment.API) > 0 || slices.Contains(g.SettingsExtensions, ExtensionEgress) {
		names = append(names, BudgetEgress)
	}
	for _, path := range g.Contributes {
		names = append(names, contributionBudgets(path)...)
	}
	names = append(names, pathlessBudgets(g.Contributes)...)
	out := map[string]int64{}
	for _, name := range names {
		if scopeBudget(name) {
			continue
		}
		if n, ok := BudgetDefault(name, tier); ok {
			out[name] = n
		}
	}
	if len(g.Payment.API) > 0 {
		out[BudgetEgress] = Budgets[BudgetEgress].Max.N
	}
	return out
}

// limitBinds says whether a scope's budget binds the tier (transfers_per_day binds no ov).
func limitBinds(l ScopeLimit, tier Tier) bool {
	return len(l.Tiers) == 0 || slices.Contains(l.Tiers, tier)
}

// scopeLimitDefault is the default of a scope's budget: its own in scopes.yaml, else that of
// budgets.yaml for the tier.
func scopeLimitDefault(l ScopeLimit, tier Tier) (int64, bool) {
	if l.Default.Set {
		return l.Default.N, true
	}
	return BudgetDefault(l.Name, tier)
}

// contributionBudgets are the budgets of the point, and its part, a path of contributes runs.
func contributionBudgets(path string) []string {
	c, ok := Contributions[path]
	if !ok {
		return nil
	}
	p := Points[c.Point]
	return append(slices.Clone(p.Budgets), p.Parts[c.Part].Budgets...)
}

// pathlessBudgets are the budgets of the points no path of contributes declares whose required
// point the paths run (points.yaml requires_point): intents_per_hour with ui.pages, as an
// intent comes from the add-on's pages (§8.9).
func pathlessBudgets(paths []string) []string {
	declared, run := map[string]bool{}, map[string]bool{}
	for path, c := range Contributions {
		declared[c.Point] = true
		run[c.Point] = run[c.Point] || slices.Contains(paths, path)
	}
	var out []string
	for name, p := range Points {
		if !declared[name] && p.RequiresPoint != "" && run[p.RequiresPoint] {
			out = append(out, p.Budgets...)
		}
	}
	return out
}

// scopeBudget says whether some scope has the budget: the grant keeps it by scope, so it is
// not the installation's.
func scopeBudget(name string) bool {
	for _, s := range Scopes {
		if slices.ContainsFunc(s.Limits, func(l ScopeLimit) bool { return l.Name == name }) {
			return true
		}
	}
	return false
}
