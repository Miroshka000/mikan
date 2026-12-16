package spec

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Permission is one permission of a grant (§4.1) with what the admin chose at consent.
type Permission struct {
	Scope string
	// Objects is the selector; empty means the scope's default.
	Objects Selector
	// Fields are the classes asked above the scope's base.
	Fields []FieldClass
	// SegmentFields are the fields the segment predicate filters on: tariff, group, folder,
	// tags, state or x.<ns>.<key>.
	SegmentFields []string
	// Refs are the addons whose events events.x:read reads (§7.4).
	Refs []string
	// Limits are numeric budgets; an unset one is the scope's default.
	Limits map[string]int64
	// Lists are allowlist budgets such as tariffs.
	Lists map[string][]int64
	// Ranges are range budgets such as price_per_30d_bounds, one range a currency.
	Ranges map[string][]PriceRange
}

// PriceRange bounds a price in minor units of one currency.
type PriceRange struct {
	Currency string
	Min, Max int64
}

// Grant is what an installation asks or holds: its permissions, how its secrets are
// delivered, the extensions of its settings fields and what else of the manifest can carry
// data out of the panel.
type Grant struct {
	// Namespace is the publisher's namespace, the <ns> of its own annotations x.<ns>.*.
	Namespace          string
	Permissions        []Permission
	SecretDeliveries   []string
	SettingsExtensions []string
	// Egress are the hosts of the manifest's egress.
	Egress []string
	// Contributes are the manifest's contributions by point (bot.commands, routes, ui.pages
	// and so on); events are given as events.subscribe and events.publish.
	Contributes []string
}

// outputExtensions are the settings extensions that name a host data goes to (§4.2, K4).
var outputExtensions = []string{"x-mikan-egress", "x-mikan-links"}

// quietContributions carry nothing out of the panel: the hook itself, jobs and events read.
var quietContributions = []string{"hooks", "jobs", "events.subscribe"}

// Assessment is the danger of a grant for one tier.
type Assessment struct {
	Tier        Tier
	Danger      Danger
	Permissions []AssessedPermission
	// Combos are the rules that changed the grant, in the order of Combos.
	Combos []string
}

// AssessedPermission is one permission with the selector it counts as and its own level.
type AssessedPermission struct {
	Permission
	Objects Selector
	Danger  Danger
}

// Assess computes the danger of a grant by §4.2: each permission is the max of its base, its
// selector and its fields, the grant is the max of its permissions, and then the combination
// rules apply. Thresholds of limits are not computed: scopes.yaml defines none. devMode is the
// owner's developer mode (§2.8); it matters for the local tier only.
func Assess(g Grant, tier Tier, devMode bool) (Assessment, error) {
	a := Assessment{Tier: tier}
	seen := map[string]bool{}
	for _, p := range g.Permissions {
		// One permission a scope (§4.1): two would each stay below K1, for example {subject,
		// pii} and {all}, while the grant opens pii of all once the panel holds them by scope.
		if seen[p.Scope] {
			return Assessment{}, fmt.Errorf("%s: the scope repeats", p.Scope)
		}
		seen[p.Scope] = true
		scope, err := checkPermission(p)
		if err != nil {
			return Assessment{}, err
		}
		objects := p.Objects
		if objects == "" {
			objects = scope.DefaultObjects
		}
		a.Permissions = append(a.Permissions, AssessedPermission{Permission: p, Objects: objects})
	}
	if err := checkTierLimits(g, tier, devMode); err != nil {
		return Assessment{}, err
	}
	a.applySelectorCombos(g)
	for i := range a.Permissions {
		ap := &a.Permissions[i]
		ap.Danger = permissionDanger(Scopes[ap.Scope], ap.Objects, ap.Fields, tier, devMode)
		a.Danger = max(a.Danger, ap.Danger)
	}
	a.applyDangerCombos(g)
	return a, nil
}

// checkPermission refuses a scope, selector or field class the catalogue does not allow.
func checkPermission(p Permission) (Scope, error) {
	scope, ok := Scopes[p.Scope]
	if !ok {
		return Scope{}, fmt.Errorf("unknown scope %q", p.Scope)
	}
	if p.Objects != "" && !slices.Contains(scope.Objects, p.Objects) {
		return Scope{}, fmt.Errorf("%s: selector %q is not allowed", p.Scope, p.Objects)
	}
	for _, f := range p.Fields {
		if !slices.Contains(scope.OptionalFields, f) {
			return Scope{}, fmt.Errorf("%s: field class %q cannot be asked", p.Scope, f)
		}
	}
	for _, names := range [][]string{slices.Collect(maps.Keys(p.Limits)), slices.Collect(maps.Keys(p.Lists)), slices.Collect(maps.Keys(p.Ranges))} {
		for _, name := range names {
			if !slices.ContainsFunc(scope.Limits, func(l ScopeLimit) bool { return l.Name == name }) {
				return Scope{}, fmt.Errorf("%s: %q is not a limit of the scope", p.Scope, name)
			}
		}
	}
	return scope, nil
}

// checkTierLimits refuses a grant whose scope the tier may hold only without output
// channels while the grant has one: the tier's milder level assumes the data stays (§7.6).
func checkTierLimits(g Grant, tier Tier, devMode bool) error {
	for _, p := range g.Permissions {
		if !noOutputChannels(Scopes[p.Scope], tier, devMode) {
			continue
		}
		if channel := outputChannel(g, tier, devMode); channel != "" {
			return fmt.Errorf("%s: %s may hold it only without output channels, the grant has %s", p.Scope, tier, channel)
		}
	}
	return nil
}

// outputChannel names an output channel of the grant, "" when there is none. Channels are
// more than can be listed (§4.2), so a permission other than a read or a scope held to the
// same rule counts as one.
func outputChannel(g Grant, tier Tier, devMode bool) string {
	if len(g.Egress) > 0 {
		return "egress " + g.Egress[0]
	}
	for _, ext := range g.SettingsExtensions {
		if slices.Contains(outputExtensions, ext) {
			return "settings " + ext
		}
	}
	for _, c := range g.Contributes {
		if !slices.Contains(quietContributions, c) {
			return "contributes " + c
		}
	}
	for _, p := range g.Permissions {
		if !strings.HasSuffix(p.Scope, ":read") && !noOutputChannels(Scopes[p.Scope], tier, devMode) {
			return "scope " + p.Scope
		}
	}
	return ""
}

// noOutputChannels says whether the tier holds the scope only in a grant without output channels.
func noOutputChannels(s Scope, tier Tier, devMode bool) bool {
	return !heldAsOV(s, tier, devMode) && s.TierLimits[tier].NoOutputChannels
}

// heldAsOV says whether local holds a dev_mode scope as ov does: in developer mode the tier's
// limits do not apply, and neither does the milder level that rests on them (scopes.yaml).
func heldAsOV(s Scope, tier Tier, devMode bool) bool {
	return devMode && tier == TierLocal && s.DevMode
}

// permissionDanger is max(base, objects[selector], fields[class]); a tier's entry replaces the
// base unless local holds the scope as ov.
func permissionDanger(s Scope, objects Selector, fields []FieldClass, tier Tier, devMode bool) Danger {
	d := s.Danger.Base
	if byTier, ok := s.Danger.Tiers[tier]; ok && !heldAsOV(s, tier, devMode) {
		d = byTier
	}
	d = max(d, s.Danger.Objects[objects])
	for _, f := range fields {
		d = max(d, s.Danger.Fields[f])
	}
	return d
}

// applySelectorCombos runs the rules that make a permission count as another selector (K2),
// before any level is computed, so the level, consent and review all see the wider selector.
func (a *Assessment) applySelectorCombos(g Grant) {
	for _, c := range Combos {
		if c.Then.TreatObjectsAs == "" {
			continue
		}
		fired := false
		for i := range a.Permissions {
			ap := &a.Permissions[i]
			if matchesPermission(c.When[0], c, *ap, g) {
				ap.Objects = c.Then.TreatObjectsAs
				fired = true
			}
		}
		if fired {
			a.Combos = append(a.Combos, c.ID)
		}
	}
}

// applyDangerCombos runs the rules that lift the grant's level (K1, K3, K4, K5).
func (a *Assessment) applyDangerCombos(g Grant) {
	for _, c := range Combos {
		if c.Then.DangerAtLeast == 0 || !a.holds(c, g) {
			continue
		}
		a.Combos = append(a.Combos, c.ID)
		a.Danger = max(a.Danger, c.Then.DangerAtLeast)
	}
}

// holds says whether every condition of a rule holds somewhere in the grant.
func (a *Assessment) holds(c Combo, g Grant) bool {
	for _, cond := range c.When {
		var ok bool
		switch cond.On {
		case ConditionPermission:
			ok = slices.ContainsFunc(a.Permissions, func(ap AssessedPermission) bool {
				return matchesPermission(cond, c, ap, g)
			})
		case ConditionSecret:
			ok = anyIn(g.SecretDeliveries, cond.DeliveryAny)
		case ConditionSettingsField:
			ok = anyIn(g.SettingsExtensions, cond.ExtensionsAny)
		}
		if !ok {
			return false
		}
	}
	return true
}

// matchesPermission checks one permission against a condition. The base class counts as
// asked: a scope whose base is pii sees pii as surely as one that asks for it.
func matchesPermission(cond Condition, c Combo, ap AssessedPermission, g Grant) bool {
	if cond.Scope != "" && cond.Scope != ap.Scope {
		return false
	}
	if len(cond.ObjectsAny) > 0 && !slices.Contains(cond.ObjectsAny, ap.Objects) {
		return false
	}
	fields := append([]FieldClass{Scopes[ap.Scope].BaseFields}, ap.Fields...)
	if len(cond.FieldsAny) > 0 && !anyIn(fields, cond.FieldsAny) {
		return false
	}
	return !cond.PredicateUsesSelfWritable || usesSelfWritable(ap, c.SelfWritable, g)
}

// usesSelfWritable says whether the segment filters on a field the grant lets the addon write.
func usesSelfWritable(ap AssessedPermission, selfWritable map[string][]string, g Grant) bool {
	for _, p := range g.Permissions {
		for _, pattern := range selfWritable[p.Scope] {
			pattern = strings.ReplaceAll(pattern, "<ns>", g.Namespace)
			if slices.ContainsFunc(ap.SegmentFields, func(f string) bool { return fieldMatches(pattern, f) }) {
				return true
			}
		}
	}
	return false
}

// fieldMatches compares a field with a pattern whose trailing * stands for any rest.
func fieldMatches(pattern, field string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(field, prefix)
	}
	return pattern == field
}

func anyIn[T comparable](have, want []T) bool {
	return slices.ContainsFunc(have, func(v T) bool { return slices.Contains(want, v) })
}
