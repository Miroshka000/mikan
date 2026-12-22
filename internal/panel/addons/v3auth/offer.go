package v3auth

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
)

// ScopeOffers are what the admin may give an installation beyond its grant in force (§4.8): the
// scopes the manifest of its build asks and the grant does not hold.
type ScopeOffers struct {
	grant   GrantRecord
	tier    spec.Tier
	runtime string
	checked spec.Checked
	// devUntil is the end of the developer mode of the admin who gives, zero while it is off.
	devUntil time.Time
}

// ScopeOffer is a scope as the admin gives it: what the manifest asks, the number of each budget
// it leaves out filled in with the default (spec.WithDefaults). A list or a range of a budget has
// none, so the scope that takes one stays closed until the admin sets it (§4.8).
type ScopeOffer struct {
	Objects spec.Selector
	// Danger is the level the admin confirms (Р10): crit takes his password.
	Danger spec.Danger
	// Text is what the scope lets the addon do, as the window of consent says it, and Why what
	// the author says of it in the manifest, both by language.
	Text, Why manifest.Text
	// Refused is why the admin cannot give it by a yes now, nil when he can: ErrDevModeOff for one
	// that takes his developer mode, ErrSegmentWanted or ErrExclusive.
	Refused error
	// Change is the raise of the grant in force that gives the scope (v3store.Grants.Raise).
	Change Change
}

// OffersOf reads what the manifest body, the one of the build in force, asks for inst, whose Grant
// is the slot current. devUntil is the end of the developer mode of the admin who is to give it,
// zero while it is off (§2.8). The refusals are InstalledManifest's.
func OffersOf(inst Install, body []byte, devUntil time.Time) (*ScopeOffers, error) {
	m, err := InstalledManifest(inst.IID, body)
	if err != nil {
		return nil, err
	}
	return offersOf(inst, m, devUntil)
}

// InstalledManifest reads body, the manifest of a build of iid. One installed once may be refused
// by a later panel, whose rules are stricter: an *spec.InstallError then.
func InstalledManifest(iid string, body []byte) (*manifest.Manifest, error) {
	m, err := manifest.Parse(body)
	var refused *manifest.Error
	switch {
	case errors.As(err, &refused):
		return nil, spec.ParseRefusal(refused)
	case err != nil:
		return nil, fmt.Errorf("v3auth: the manifest of %s: %w", iid, err)
	}
	return m, nil
}

// HeldDanger is the level of the whole grant inst holds as Grant (§4.2), whose build has the
// manifest m: what the admin confirms as he opens the installation a host of his own, a way out for
// all it reads (§3.3, §4.8). A grant or a manifest this panel's rules no longer take is an
// *spec.InstallError.
func HeldDanger(inst Install, m *manifest.Manifest) (spec.Danger, error) {
	o, err := offersOf(inst, m, time.Time{})
	if err != nil {
		return 0, err
	}
	held, err := spec.Assess(o.held(), o.tier, !o.grant.DevUntil.IsZero())
	if err != nil {
		return 0, &spec.InstallError{Code: spec.CodeTierDenied, Reason: err.Error()}
	}
	return held.Danger, nil
}

// CheckInstalled is what the manifest m of an installed build asks by the rules of this panel for
// tier. The build is installed, so neither the host nor the developer mode is asked of it anew.
func CheckInstalled(m *manifest.Manifest, tier spec.Tier) (spec.Checked, *spec.InstallError) {
	return spec.CheckManifest(m, spec.CheckEnv{Tier: tier, DevMode: true, PanelFeatures: spec.PanelFeatures(),
		HostFeatures: slices.Collect(maps.Keys(spec.HostFeatures))})
}

func offersOf(inst Install, m *manifest.Manifest, devUntil time.Time) (*ScopeOffers, error) {
	tier := spec.Tier(inst.Tier)
	checked, refused := CheckInstalled(m, tier) // the mode is asked of the scope given (Of)
	if refused != nil {
		return nil, refused
	}
	return &ScopeOffers{grant: *inst.Grant, tier: tier, runtime: m.Runtime.Type, checked: checked, devUntil: devUntil}, nil
}

// Of is the offer of scope: ErrNotOffered when the grant holds it, the manifest does not ask it or
// its phase is not open, and an *spec.InstallError when the tier does not hold it at all.
func (o *ScopeOffers) Of(scope string) (ScopeOffer, error) {
	i := slices.IndexFunc(o.checked.Grant.Permissions, func(p spec.Permission) bool { return p.Scope == scope })
	if _, held := o.grant.Permissions[scope]; held || i < 0 {
		return ScopeOffer{}, ErrNotOffered
	}
	asked := spec.WithDefaults(o.checked.Grant.Permissions[i], o.tier)
	asked.Objects = cmp.Or(asked.Objects, spec.Scopes[scope].DefaultObjects) // a segment by default is one all the same
	if err := spec.Eligible(asked, o.tier, true, o.runtime); err != nil {
		return ScopeOffer{}, &spec.InstallError{Code: spec.CodeTierDenied, Value: scope, Reason: err.Error()}
	}
	// The mode is the whole grant's: one that holds a scope of it takes the mode for any other too.
	inMode := !o.grant.DevUntil.IsZero() || spec.Eligible(asked, o.tier, false, o.runtime) != nil
	before := o.held()
	after := before
	after.Permissions = append(slices.Clone(before.Permissions), asked)
	offer, err := o.assess(before, after, asked, inMode)
	if err != nil {
		return ScopeOffer{}, err
	}
	switch {
	case spec.Scopes[scope].Exclusive:
		offer.Refused = ErrExclusive
	case asked.Objects == spec.SelectorSegment:
		offer.Refused = ErrSegmentWanted
	case inMode && o.devUntil.IsZero():
		offer.Refused = ErrDevModeOff
	}
	return offer, nil
}

// held is the grant in force as addons/spec reads one: all the manifest asks but for the
// permissions, which are the admin's.
func (o *ScopeOffers) held() spec.Grant {
	g := o.checked.Grant
	g.ContactsWindowDays, g.Permissions = o.grant.ContactsWindowDays, nil
	for _, scope := range slices.Sorted(maps.Keys(o.grant.Permissions)) {
		g.Permissions = append(g.Permissions, o.heldPermission(scope))
	}
	return g
}

// heldPermission is the permission of scope the grant in force holds. The refs of one are the
// manifest's: the grant does not keep them.
func (o *ScopeOffers) heldPermission(scope string) spec.Permission {
	p := o.grant.Permissions[scope]
	out := spec.Permission{Scope: scope, Limits: p.Limits, Lists: o.grant.Allowlists[scope], Segment: spec.Segment(o.grant.Segments[scope])}
	if len(p.Objects) > 0 {
		out.Objects = spec.Selector(p.Objects[0]) // one selector a permission (§4.1)
	}
	for _, f := range p.Fields {
		out.Fields = append(out.Fields, spec.FieldClass(f))
	}
	if ranges := o.grant.Ranges[scope]; len(ranges) > 0 {
		out.Ranges = make(map[string][]spec.PriceRange, len(ranges))
		for budget, bounds := range ranges {
			for _, currency := range slices.Sorted(maps.Keys(bounds)) {
				out.Ranges[budget] = append(out.Ranges[budget], spec.PriceRange{Currency: currency, Min: bounds[currency].Min, Max: bounds[currency].Max})
			}
		}
	}
	if i := slices.IndexFunc(o.checked.Grant.Permissions, func(a spec.Permission) bool { return a.Scope == scope }); i >= 0 {
		out.Refs = o.checked.Grant.Permissions[i].Refs
	}
	return out
}

// assess is the offer of asked, which raises the grant before to after: inMode when the
// installation holds it in the developer mode.
func (o *ScopeOffers) assess(before, after spec.Grant, asked spec.Permission, inMode bool) (ScopeOffer, error) {
	was, err := spec.Assess(before, o.tier, !o.grant.DevUntil.IsZero())
	var now spec.Assessment
	if err == nil {
		now, err = spec.Assess(after, o.tier, inMode)
	}
	if err != nil {
		// What the tier holds only without a way out of the panel (§7.6), beside one that has it, or
		// what a later panel no longer lets the tier hold.
		return ScopeOffer{}, &spec.InstallError{Code: spec.CodeTierDenied, Value: asked.Scope, Reason: err.Error()}
	}
	offer := ScopeOffer{Danger: spec.RaiseDanger(was, now), Text: manifest.Text{}, Why: o.checked.Texts.Why[asked.Scope], Change: o.change(asked)}
	if inMode {
		offer.Change.DevUntil = o.devUntil
	}
	for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
		lines, err := spec.Consent(now, lang)
		if err != nil {
			return ScopeOffer{}, fmt.Errorf("v3auth: the text of %s: %w", asked.Scope, err)
		}
		line := lines[len(lines)-1] // in the grant's order: asked is the last
		offer.Text[string(lang)], offer.Objects = line.Text, line.Objects
	}
	return offer, nil
}

// change is the raise of the grant in force by asked, with the events of the subscription asked
// reads.
func (o *ScopeOffers) change(asked spec.Permission) Change {
	given := addonauth.Permission{Limits: asked.Limits}
	if asked.Objects != "" {
		given.Objects = []addonauth.Selector{addonauth.Selector(asked.Objects)}
	}
	for _, f := range asked.Fields {
		given.Fields = append(given.Fields, addonauth.FieldClass(f))
	}
	permissions := maps.Clone(o.grant.Permissions)
	if permissions == nil {
		permissions = addonauth.Grant{}
	}
	permissions[asked.Scope] = given
	c := Change{BaseRev: o.grant.Rev, Permissions: permissions, Allowlists: o.grant.Allowlists, Ranges: o.grant.Ranges, Segments: o.grant.Segments}
	for _, event := range o.checked.Events {
		if spec.EventScope(event) == asked.Scope && !slices.Contains(o.grant.Events, event) {
			c.Events = append(c.Events, event)
		}
	}
	if c.Events != nil {
		c.Events = append(slices.Clone(o.grant.Events), c.Events...)
	}
	return c
}
