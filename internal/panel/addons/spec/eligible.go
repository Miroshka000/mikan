package spec

import (
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Eligible says whether an installation of the tier may hold a permission of the scope (§2.5,
// §4.3): nil when it may. In the owner's developer mode local holds what is otherwise for
// official and verified addons alone, but only as a process of the admin (runtime external): an
// image may be anyone's (§2.8).
func Eligible(p Permission, tier Tier, devMode bool, runtime string) error {
	s, ok := Scopes[p.Scope]
	if !ok {
		return fmt.Errorf("unknown scope %q", p.Scope)
	}
	if slices.Contains(s.Tiers, tier) || heldAsOV(s, tier, inDevMode(tier, devMode, runtime)) {
		return nil
	}
	return refusedTier(p.Scope, tier, s.DevMode)
}

// inDevMode says whether the owner's developer mode holds for an installation of the tier and
// the runtime.
func inDevMode(tier Tier, devMode bool, runtime string) bool {
	return devMode && tier == TierLocal && runtime == manifest.RuntimeExternal
}

// refusedTier says that what is not for the tier; byMode is what local has in developer mode.
func refusedTier(what string, tier Tier, byMode bool) error {
	if byMode && tier == TierLocal {
		return fmt.Errorf("%s is not for the tier %s outside of developer mode, which covers a process alone (runtime external)", what, tier)
	}
	return fmt.Errorf("%s is not for the tier %s", what, tier)
}

// eligibleContribution says whether the tier may make a contribution: by the tiers of its part
// where the part has its own, else by its point's, or by a part that takes the point's path for
// the tier alone, as hooks.before does for community. devMode is inDevMode's.
func eligibleContribution(path string, tier Tier, devMode bool) error {
	c := Contributions[path]
	p := Points[c.Point]
	tiers, byMode := p.Tiers, p.DevMode
	if part, ok := p.Parts[c.Part]; ok && len(part.Tiers) > 0 {
		tiers, byMode = part.Tiers, part.DevMode
	}
	if slices.Contains(tiers, tier) || byMode && devMode && tier == TierLocal {
		return nil
	}
	if _, ok := partOf(p, c.Part, tier, true); ok && c.Part == "" {
		return nil
	}
	return refusedTier(path, tier, byMode)
}

// eligibleHook says whether the tier may have the hook of the point before.*: one that has
// hooks.before by a part of it has the hooks that part allows.
func eligibleHook(point string, tier Tier, devMode bool) error {
	p := Points[Contributions[hooksPath].Point]
	if slices.Contains(p.Tiers, tier) || p.DevMode && devMode && tier == TierLocal {
		return nil
	}
	if part, ok := partOf(p, "", tier, true); ok && slices.Contains(part.HooksAllowed, point) {
		return nil
	}
	return refusedTier("the hook "+point, tier, p.DevMode)
}
