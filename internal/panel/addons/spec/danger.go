package spec

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Assessment is the danger of a grant for one tier.
type Assessment struct {
	Tier        Tier
	Danger      Danger
	Permissions []AssessedPermission
	// Contributions are the grant's contributions that work, each with its own level.
	Contributions []AssessedContribution
	// Channels are the ways data leaves the panel under the grant (§4.2), each once.
	Channels []Channel
	// Combos are the rules that changed the grant, in the order of Combos.
	Combos []string
	// Inactive is the grant's: what waits without a level of its own (§3.4).
	Inactive []Inactive
}

// AssessedPermission is one permission with the selector it counts as and its own level.
type AssessedPermission struct {
	Permission
	Objects Selector
	Danger  Danger
}

// Assess computes the danger of a grant by §4.2: each permission is the max of its base, its
// selector and its fields, each contribution has the level of its point for the tier
// (points.yaml), the grant is the max of them all, and then the combination rules apply.
// Thresholds of limits are not computed: scopes.yaml defines none. devMode is the owner's
// developer mode (§2.8); it matters for the local tier only. What is inactive counts in no
// level: it does not work until a consent opens it (§3.4).
func Assess(g Grant, tier Tier, devMode bool) (Assessment, error) {
	a := Assessment{Tier: tier, Inactive: slices.Clone(g.Inactive)}
	if err := a.addPermissions(g.Permissions); err != nil {
		return Assessment{}, err
	}
	if err := a.addContributions(g.Contributes, devMode); err != nil {
		return Assessment{}, err
	}
	a.applySelectorCombos(g)
	a.Channels = channels(g, a.Permissions, tier, devMode)
	if err := checkTierLimits(g, tier, devMode, a.Channels); err != nil {
		return Assessment{}, err
	}
	for i := range a.Permissions {
		ap := &a.Permissions[i]
		ap.Danger = permissionDanger(Scopes[ap.Scope], ap.Objects, ap.Fields, tier, devMode)
		a.Danger = max(a.Danger, ap.Danger)
	}
	for _, c := range a.Contributions {
		a.Danger = max(a.Danger, c.Danger)
	}
	a.applyDangerCombos(g)
	return a, nil
}

// addPermissions checks each permission against the catalogue and takes it with the selector
// it asks or its scope's default.
func (a *Assessment) addPermissions(perms []Permission) error {
	seen := map[string]bool{}
	for _, p := range perms {
		// One permission a scope (§4.1): two would each stay below K1, for example {subject,
		// pii} and {all}, while the grant opens pii of all once the panel holds them by scope.
		if seen[p.Scope] {
			return fmt.Errorf("%s: the scope repeats", p.Scope)
		}
		seen[p.Scope] = true
		scope, err := checkPermission(p)
		if err != nil {
			return err
		}
		a.Permissions = append(a.Permissions, AssessedPermission{Permission: p, Objects: objectsOf(scope, p)})
	}
	return nil
}

// addContributions assesses each contribution by its path of contributes.
func (a *Assessment) addContributions(paths []string, devMode bool) error {
	for _, path := range paths {
		c, err := assessContribution(path, a.Tier, devMode)
		if err != nil {
			return err
		}
		a.Contributions = append(a.Contributions, c)
	}
	return nil
}

// objectsOf is the selector a permission asks, its scope's default when it names none.
func objectsOf(s Scope, p Permission) Selector {
	if p.Objects == "" {
		return s.DefaultObjects
	}
	return p.Objects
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

// checkTierLimits refuses a grant whose scope or contribution the tier may hold only without
// output channels while the grant has some: the tier's milder level assumes the data stays
// (§7.6), for the contribution of hooks as for the scopes of its hooks.
func checkTierLimits(g Grant, tier Tier, devMode bool, out []Channel) error {
	if len(out) == 0 {
		return nil
	}
	var held []string
	for _, p := range g.Permissions {
		if noOutputChannels(Scopes[p.Scope], tier, devMode) {
			held = append(held, p.Scope)
		}
	}
	for _, path := range g.Contributes {
		if contributionNoOutputChannels(path, tier, devMode) {
			held = append(held, contributesPrefix+path)
		}
	}
	if len(held) == 0 {
		return nil
	}
	return &outputChannelsError{held: held, tier: tier, out: out}
}

// outputChannelsError is a grant with ways out of the panel that holds what its tier has only
// without them: held are the scopes and the contributions as contributes.<path>, never none.
type outputChannelsError struct {
	held []string
	tier Tier
	out  []Channel
}

func (e *outputChannelsError) Error() string {
	return fmt.Sprintf("%s: %s may hold them only without output channels, the grant has %s",
		strings.Join(e.held, ", "), e.tier, channelNames(e.out))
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

// applyDangerCombos runs the rules that lift the grant's level (K1, K3–K7) and the levels of
// the permissions they are over.
func (a *Assessment) applyDangerCombos(g Grant) {
	for _, c := range Combos {
		if c.Then.DangerAtLeast == 0 || !a.holds(c, g) {
			continue
		}
		a.Combos = append(a.Combos, c.ID)
		a.Danger = max(a.Danger, c.Then.DangerAtLeast)
		a.liftMatched(c, g)
	}
}

// liftMatched raises the permissions a rule's conditions name to the rule's level, so a line
// of the window shows the level of its scope with the rules over it, and a change of the scope
// asks the password by it (Р10). A rule over secrets or settings lifts the grant alone.
func (a *Assessment) liftMatched(c Combo, g Grant) {
	for i := range a.Permissions {
		ap := &a.Permissions[i]
		if slices.ContainsFunc(c.When, func(cond Condition) bool {
			return cond.On == ConditionPermission && matchesPermission(cond, c, *ap, g)
		}) {
			ap.Danger = max(ap.Danger, c.Then.DangerAtLeast)
		}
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
			ok = slices.ContainsFunc(g.Secrets, func(s Secret) bool {
				return slices.Contains(cond.DeliveryAny, s.delivery()) && (!cond.WithHosts || s.hasHosts())
			})
		case ConditionSettingsField:
			ok = anyIn(g.SettingsExtensions, cond.ExtensionsAny)
		case ConditionPublicChat:
			ok = g.PublicChats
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
	fields := ap.Segment.Fields()
	for _, p := range g.Permissions {
		for _, pattern := range selfWritable[p.Scope] {
			pattern = strings.ReplaceAll(pattern, "<ns>", g.Namespace)
			if slices.ContainsFunc(fields, func(f string) bool { return fieldMatches(pattern, f) }) {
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
