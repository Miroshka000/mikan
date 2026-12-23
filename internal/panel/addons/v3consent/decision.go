package v3consent

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// decision is what the admin approves by a window: the grant and all that comes with it.
type decision struct {
	record v3auth.GrantRecord
	danger spec.Danger
	// unset is the scope that waits for the conditions of its segment, "" for none: without them
	// nothing is approved (Р7).
	unset string

	grant    spec.Grant
	assessed spec.Assessment
	changes  changes
}

// Apply is the grant the admin approves by a window Build made and the level he confirms: crit
// takes his password (Р10). The grant goes into v3store.Grants.Approve as it is, which adds the
// slot, the rev and the owner; ConsentSHA256 is the window's. A segment without conditions is a
// *ChoiceError: such a window is shown, for the admin to set them, and never approved.
func Apply(w ConsentWindow) (v3auth.GrantRecord, spec.Danger, error) {
	d := w.decision
	switch {
	case d == nil:
		return v3auth.GrantRecord{}, 0, errors.New("v3consent: Apply wants a window Build made")
	case d.unset != "":
		return v3auth.GrantRecord{}, 0, refuseChoice(fieldScopes+d.unset+fieldSegment, CodeSegmentRequired, "the segment has no conditions")
	}
	return d.record, d.danger, nil
}

// decide works out what the admin approves by the offer as it stands.
func (o *offer) decide() (*decision, error) {
	d := &decision{grant: o.given()}
	for _, s := range o.scopes {
		if !s.denied && s.unset() {
			d.unset = s.asked.Scope
			break
		}
	}
	// Each choice was held to its scope, and the carried ones to what the version asks; the whole is
	// held to the ceilings once more, as nothing after this looks at what was asked.
	if err := o.narrows(d.grant); err != nil {
		return nil, fmt.Errorf("v3consent: the window gives more than the addon asks: %w", err)
	}
	devMode := o.checked.NeedsDevMode(d.grant, o.tier)
	var err error
	if d.assessed, err = spec.Assess(d.grant, o.tier, devMode); err != nil {
		return nil, fmt.Errorf("v3consent: %w", err)
	}
	d.danger = max(d.assessed.Danger, spec.DangerLow) // an addon that asks nothing has no level
	d.changes = o.changes(d.grant)
	sum, err := o.form(d).sum()
	if err != nil {
		return nil, err
	}
	d.record = o.record(d.grant)
	d.record.ConsentSHA256 = sum
	if devMode {
		d.record.DevUntil = o.in.DevUntil
	}
	return d, nil
}

// narrows holds a grant to the ceilings, but for a segment nobody has set yet.
func (o *offer) narrows(g spec.Grant) error {
	g.Permissions = slices.DeleteFunc(slices.Clone(g.Permissions), func(p spec.Permission) bool {
		return p.Objects == spec.SelectorSegment && p.Segment.Empty()
	})
	return spec.NarrowGrant(o.ceilings(), g)
}

// record is the grant as the panel keeps it: every selector and number written out, as an addon
// may do only what its grant names.
func (o *offer) record(g spec.Grant) v3auth.GrantRecord {
	v := o.in.Version
	r := v3auth.GrantRecord{Digest: v.Digest, ManifestSHA256: v.ManifestSHA256, ContactsWindowDays: g.ContactsWindowDays,
		Permissions: addonauth.Grant{}, Allowlists: map[string]map[string][]int64{}, Ranges: map[string]map[string]v3auth.PriceRanges{},
		Segments: map[string]v3auth.Segment{}, Events: o.events()}
	for _, p := range g.Permissions {
		r.Permissions[p.Scope] = permissionRecord(p)
		if p.Lists != nil {
			r.Allowlists[p.Scope] = p.Lists
		}
		if p.Ranges != nil {
			r.Ranges[p.Scope] = rangesRecord(p.Ranges)
		}
		if p.Objects == spec.SelectorSegment {
			r.Segments[p.Scope] = v3auth.Segment(p.Segment)
		}
	}
	for _, s := range o.scopes {
		if s.denied {
			r.DeniedOptional = append(r.DeniedOptional, s.asked.Scope)
		}
	}
	slices.Sort(r.DeniedOptional)
	for _, in := range g.Inactive {
		r.Inactive = append(r.Inactive, v3auth.Inactive(in))
	}
	if slices.Contains(g.Contributes, bundlePath) {
		r.UIBundle = v.Manifest.Contributes.UI.Bundle
	}
	return r
}

func permissionRecord(p spec.Permission) addonauth.Permission {
	out := addonauth.Permission{Limits: maps.Clone(p.Limits)}
	if p.Objects != "" {
		out.Objects = []addonauth.Selector{addonauth.Selector(p.Objects)}
	}
	for _, f := range p.Fields {
		out.Fields = append(out.Fields, addonauth.FieldClass(f))
	}
	return out
}

func rangesRecord(ranges map[string][]spec.PriceRange) map[string]v3auth.PriceRanges {
	out := make(map[string]v3auth.PriceRanges, len(ranges))
	for budget, list := range ranges {
		bounds := v3auth.PriceRanges{}
		for _, r := range list {
			bounds[r.Currency] = v3auth.PriceBounds{Min: r.Min, Max: r.Max}
		}
		out[budget] = bounds
	}
	return out
}
