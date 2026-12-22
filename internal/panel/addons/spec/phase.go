package spec

import (
	"maps"
	"slices"
	"strconv"
)

// OpenPhase is the phase of the release plan this panel has open (§16.13, §19). What the
// contract gives to a later one waits in the inactive list of a grant (§3.4).
const OpenPhase = 1

// PanelFeatures are the capabilities this panel has (§12.2), sorted: those engines.features of a
// manifest may ask and the handshake offers.
func PanelFeatures() []string {
	var out []string
	for name, f := range Features {
		if f.Side == FeatureOfPanel && f.Phase <= OpenPhase {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// scopeOpen says whether the panel gives the scope now. One that comes with a later minor of the
// addon API has that minor for its phase, such as 3.1, and no phase opens it yet.
func scopeOpen(s Scope) bool {
	phase, err := strconv.Atoi(s.Phase)
	return err == nil && phase <= OpenPhase
}

// contributionPhase is the phase that opens a path of contributes for the tier. A point whose
// parts or tiers open apart has a phase for each: the path goes by its part, else by the tier,
// else by the part that takes the path for the tier, as hooks of local go by the part of
// community. With none of them it waits for the point's last phase.
func contributionPhase(path string, tier Tier) int {
	c := Contributions[path]
	p := Points[c.Point]
	if len(p.Phases) == 0 {
		return p.Phase
	}
	keys := []string{c.Part, string(tier)}
	for _, name := range slices.Sorted(maps.Keys(p.Parts)) {
		if part := p.Parts[name]; part.Contributes == "" && slices.Contains(part.Tiers, tier) {
			keys = append(keys, name)
		}
	}
	for _, key := range keys {
		if phase, ok := p.Phases[key]; ok {
			return phase
		}
	}
	return slices.Max(slices.Collect(maps.Values(p.Phases)))
}
