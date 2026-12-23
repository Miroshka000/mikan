package spec

import (
	"fmt"
	"maps"
	"slices"
)

// AssessedContribution is a contribution that works with its point, the part its path names
// and its own level: 0 when its point's level is that of its scopes (points.yaml danger.base:
// scopes), which the permissions bring.
type AssessedContribution struct {
	Path, Point, Part string
	Danger            Danger
}

// assessContribution finds the point of a path of contributes and the contribution's level
// for the tier (§8.0): payment.provider and bot.holder are crit, notify.channel is crit for
// the tiers that are not official.
func assessContribution(path string, tier Tier, devMode bool) (AssessedContribution, error) {
	c, ok := Contributions[path]
	if !ok {
		return AssessedContribution{}, fmt.Errorf("unknown contribution %q", path)
	}
	return AssessedContribution{Path: path, Point: c.Point, Part: c.Part,
		Danger: contributionDanger(Points[c.Point], c.Part, tier, devMode)}, nil
}

// contributionDanger is the part's level when the part has one of its own, else the point's,
// by the tier when the level gives one for it.
func contributionDanger(p Point, part string, tier Tier, devMode bool) Danger {
	byTier := pointByTier(p, tier, devMode)
	d := p.Danger
	if pp, ok := partOf(p, part, tier, byTier); ok && pp.Danger != nil {
		d = *pp.Danger
	}
	if n, ok := d.ByTier[tier]; ok && byTier {
		return n
	}
	return d.Base
}

// contributionNoOutputChannels says whether the tier holds a contribution by a part it may have
// only in a grant without output channels, as community holds hooks.before (§7.6): the part's
// milder level assumes the data stays.
func contributionNoOutputChannels(path string, tier Tier, devMode bool) bool {
	c := Contributions[path]
	p := Points[c.Point]
	pp, ok := partOf(p, c.Part, tier, pointByTier(p, tier, devMode))
	return ok && pp.RequiresNoOutputChannels
}

// pointByTier says whether the tier holds the point by its own terms: in developer mode local
// holds a dev_mode point as ov does, without its tier's milder level, as for a scope (heldAsOV).
func pointByTier(p Point, tier Tier, devMode bool) bool {
	return !devMode || tier != TierLocal || !p.DevMode
}

// contributionOfDevMode says whether a contribution is of the developer mode by its point or its part.
func contributionOfDevMode(path string) bool {
	c := Contributions[path]
	p := Points[c.Point]
	return p.DevMode || p.Parts[c.Part].DevMode
}

// partOf is the part a contribution belongs to: the one its path names, else, when byTier, one
// that takes the point's path for some tiers only, as hooks.before does for community.
func partOf(p Point, part string, tier Tier, byTier bool) (PointPart, bool) {
	if part != "" {
		pp, ok := p.Parts[part]
		return pp, ok
	}
	if !byTier {
		return PointPart{}, false
	}
	for _, name := range slices.Sorted(maps.Keys(p.Parts)) {
		if pp := p.Parts[name]; pp.Contributes == "" && slices.Contains(pp.Tiers, tier) {
			return pp, true
		}
	}
	return PointPart{}, false
}
