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

// Budgets of budgets.yaml that bind an installation rather than a scope (§4.6).
const (
	budgetRPS       = "rps"
	budgetMutations = "mutations"
	budgetKV        = "kv_mib"
	budgetEgress    = "egress_mib_per_day"
)

// installBudgets bind every installation: its request rates and its KV, which needs no scope.
var installBudgets = []string{budgetRPS, budgetMutations, budgetKV}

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
// tier, with their defaults (§4.6): the request rates and KV always, egress with a host to go
// to, and those of the points its contributions run that are no scope's.
func InstallBudgets(g Grant, tier Tier) map[string]int64 {
	names := slices.Clone(installBudgets)
	if len(g.Egress) > 0 || len(g.Payment.API) > 0 || slices.Contains(g.SettingsExtensions, ExtensionEgress) {
		names = append(names, budgetEgress)
	}
	for _, path := range g.Contributes {
		names = append(names, contributionBudgets(path)...)
	}
	out := map[string]int64{}
	for _, name := range names {
		if scopeBudget(name) {
			continue
		}
		if n, ok := BudgetDefault(name, tier); ok {
			out[name] = n
		}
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
