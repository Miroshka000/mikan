package v3auth

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"reflect"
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
	runtime manifest.Runtime
	checked spec.Checked
	// devUntil is the end of the developer mode of the admin who gives, zero while it is off.
	devUntil time.Time
	// publicChats is Install.PublicChats.
	publicChats bool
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
	// Widened are the scopes the grant holds already that this one makes more of, by the rules of
	// combinations (К2) or by the developer mode: he gives that along with it.
	Widened []WidenedScope
	// Pairs are what the grant reads with every way out of it (И6), of the reads the scope adds or
	// gives another way out or other objects.
	Pairs []OfferedPair
	// Refused is why the admin cannot give it by a yes now, nil when he can: ErrDevModeOff for one
	// that takes his developer mode, ErrSegmentWanted, ErrExclusive or ErrNeedsScope.
	Refused error
	// Change is the raise of the grant in force that gives the scope (v3store.Grants.Raise).
	Change Change
}

// WidenedScope is a scope the grant holds as it is once the admin gives the one offered: whose
// objects it counts as, its level and what it lets the addon do then, by language.
type WidenedScope struct {
	Scope   string
	Objects spec.Selector
	Danger  spec.Danger
	Text    manifest.Text
}

// OfferedPair is what the addon reads and where it can send it, as the window of consent says it,
// by language.
type OfferedPair struct {
	Reads manifest.Text
	To    []manifest.Text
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
	return spec.CheckManifest(m, spec.CheckEnv{Tier: tier, DevMode: true, HostBuilt: spec.NamedHostBuilt(m.Runtime), PanelFeatures: spec.PanelFeatures(),
		HostFeatures: slices.Collect(maps.Keys(spec.HostFeatures))})
}

func offersOf(inst Install, m *manifest.Manifest, devUntil time.Time) (*ScopeOffers, error) {
	tier := spec.Tier(inst.Tier)
	checked, refused := CheckInstalled(m, tier) // the mode is asked of the scope given (Of)
	if refused != nil {
		return nil, refused
	}
	return &ScopeOffers{grant: *inst.Grant, tier: tier, runtime: m.Runtime, checked: checked, devUntil: devUntil, publicChats: inst.PublicChats}, nil
}

// Of is the offer of scope: ErrNotOffered when the grant holds it, the manifest does not ask it or
// its phase is not open, and an *spec.InstallError when the tier does not hold it at all.
func (o *ScopeOffers) Of(scope string) (ScopeOffer, error) {
	most := o.asked(scope)
	if _, held := o.grant.Permissions[scope]; held || most == nil {
		return ScopeOffer{}, ErrNotOffered
	}
	asked := *most
	if err := spec.Eligible(asked, o.tier, true, o.runtime.Type, spec.NamedHostBuilt(o.runtime)); err != nil {
		return ScopeOffer{}, &spec.InstallError{Code: spec.CodeTierDenied, Value: scope, Reason: err.Error()}
	}
	// The mode is the whole grant's: one that holds a scope of it takes the mode for any other too.
	inMode := !o.grant.DevUntil.IsZero() || spec.Eligible(asked, o.tier, false, o.runtime.Type, false) != nil
	before := o.held()
	after := o.grantOf(append(slices.Clone(before.Permissions), asked), before.ContactsWindowDays)
	offer, err := o.assess(before, after, asked, inMode)
	if err != nil {
		return ScopeOffer{}, err
	}
	switch {
	case spec.Scopes[scope].Exclusive:
		offer.Refused = ErrExclusive
	case spec.MissingScope(scope, o.grant.holds) != "":
		offer.Refused = ErrNeedsScope
	case asked.Objects == spec.SelectorSegment:
		offer.Refused = ErrSegmentWanted
	case inMode && o.devUntil.IsZero():
		offer.Refused = ErrDevModeOff
	}
	return offer, nil
}

// asked is what the manifest asks of scope with nothing left to a default, neither the selector (a
// segment by default is one all the same) nor a number: a list and a range, which no manifest asks,
// are not there. nil for a scope it does not ask, or one of a later phase.
func (o *ScopeOffers) asked(scope string) *spec.Permission {
	p := permissionOf(o.checked.Grant, scope)
	if p == nil {
		return nil
	}
	asked := spec.WithDefaults(*p, o.tier)
	asked.Objects = cmp.Or(asked.Objects, spec.Scopes[scope].DefaultObjects)
	return &asked
}

// held is the grant in force as addons/spec reads one.
func (o *ScopeOffers) held() spec.Grant {
	permissions := make([]spec.Permission, 0, len(o.grant.Permissions))
	for _, scope := range slices.Sorted(maps.Keys(o.grant.Permissions)) {
		permissions = append(permissions, o.heldPermission(scope))
	}
	return o.grantOf(permissions, o.grant.ContactsWindowDays)
}

// grantOf is a grant of permissions with a window of contacts of days, which are the admin's, and of
// all else the manifest asks what works with them.
func (o *ScopeOffers) grantOf(permissions []spec.Permission, days int) spec.Grant {
	g := o.checked.Grant
	g.Permissions, g.ContactsWindowDays, g.PublicChats = permissions, days, o.publicChats
	g.Contributes = slices.DeleteFunc(slices.Clone(g.Contributes), func(path string) bool { return !o.works(path, g) })
	return g
}

// subscribePath is the path of contributes of the events an addon subscribes to.
const subscribePath = "events.subscribe"

// works says whether the contribution at path does anything in g (§8.0): without bot:holder the
// addon is no holder of the bot, and a subscription does nothing when no scope of g reads any of its
// events.
func (o *ScopeOffers) works(path string, g spec.Grant) bool {
	if path == subscribePath {
		return slices.ContainsFunc(o.checked.Events, func(event string) bool { return permissionOf(g, spec.EventScope(event)) != nil })
	}
	c := spec.Contributions[path]
	scopes := spec.Points[c.Point].Scopes
	if part := spec.Points[c.Point].Parts[c.Part]; part.Scopes != nil {
		scopes = part.Scopes
	}
	return !slices.ContainsFunc(scopes, func(scope string) bool {
		return permissionOf(o.checked.Grant, scope) != nil && permissionOf(g, scope) == nil
	})
}

// permissionOf is the permission of scope in g, nil without one.
func permissionOf(g spec.Grant, scope string) *spec.Permission {
	i := slices.IndexFunc(g.Permissions, func(p spec.Permission) bool { return p.Scope == scope })
	if i < 0 {
		return nil
	}
	return &g.Permissions[i]
}

// heldPermission is the permission of scope the grant in force holds. A budget the grant leaves out
// allows nothing (§4.6), so it is a zero here, never the default addons/spec would fill in or write
// into the text. The refs of one are the manifest's: the grant does not keep them.
func (o *ScopeOffers) heldPermission(scope string) spec.Permission {
	p := o.grant.Permissions[scope]
	out := spec.Permission{Scope: scope, Limits: map[string]int64{}, Lists: o.grant.Allowlists[scope], Segment: spec.Segment(o.grant.Segments[scope])}
	for budget := range spec.WithDefaults(spec.Permission{Scope: scope}, o.tier).Limits {
		out.Limits[budget] = 0
	}
	maps.Copy(out.Limits, p.Limits)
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
	if asked := permissionOf(o.checked.Grant, scope); asked != nil {
		out.Refs = asked.Refs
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
	if err := offer.describe(was, now); err != nil {
		return ScopeOffer{}, fmt.Errorf("v3auth: the text of %s: %w", asked.Scope, err)
	}
	return offer, nil
}

// describe says in both languages what the admin gives by the raise of the grant assessed as was to
// now, whose last permission is the one offered: the scope itself, and what it makes of the rest.
func (offer *ScopeOffer) describe(was, now spec.Assessment) error {
	last := len(now.Permissions) - 1
	offer.Objects = now.Permissions[last].Objects
	var widened []int // by their place in the grant, the same in was
	for i, before := range was.Permissions {
		after := now.Permissions[i]
		if after.Objects != before.Objects || after.Danger != before.Danger {
			widened = append(widened, i)
			offer.Widened = append(offer.Widened, WidenedScope{Scope: after.Scope, Objects: after.Objects, Danger: after.Danger, Text: manifest.Text{}})
		}
	}
	pairs := newPairs(was, now)
	for _, p := range pairs {
		pair := OfferedPair{Reads: manifest.Text{}, To: make([]manifest.Text, len(p.To))}
		for i := range pair.To {
			pair.To[i] = manifest.Text{}
		}
		offer.Pairs = append(offer.Pairs, pair)
	}
	for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
		lines, err := spec.Consent(now, lang)
		if err != nil {
			return err
		}
		offer.Text[string(lang)] = lines[last].Text
		for i, at := range widened {
			offer.Widened[i].Text[string(lang)] = lines[at].Text
		}
		told, err := spec.PairLines(pairs, lang)
		if err != nil {
			return err
		}
		for i, line := range told {
			offer.Pairs[i].Reads[string(lang)] = line.Reads
			for j, to := range line.To {
				offer.Pairs[i].To[j][string(lang)] = to
			}
		}
	}
	return nil
}

// newPairs are the pairs of now that was has not in the same form. The hosts of the settings go by
// the field they are entered in: the admin entered them himself.
func newPairs(was, now spec.Assessment) []spec.Pair {
	before := spec.Pairs(was, nil)
	return slices.DeleteFunc(spec.Pairs(now, nil), func(p spec.Pair) bool {
		return slices.ContainsFunc(before, func(b spec.Pair) bool { return reflect.DeepEqual(b, p) })
	})
}

// change is the raise of the grant in force by asked, with the events of the subscription asked
// reads.
func (o *ScopeOffers) change(asked spec.Permission) Change {
	permissions := maps.Clone(o.grant.Permissions)
	if permissions == nil {
		permissions = addonauth.Grant{}
	}
	permissions[asked.Scope] = permissionRecord(asked)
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

// permissionRecord is p as a grant keeps it, but for its lists, ranges and segment, which stand
// apart from it (GrantRecord).
func permissionRecord(p spec.Permission) addonauth.Permission {
	out := addonauth.Permission{Limits: p.Limits}
	if p.Objects != "" {
		out.Objects = []addonauth.Selector{addonauth.Selector(p.Objects)}
	}
	for _, f := range p.Fields {
		out.Fields = append(out.Fields, addonauth.FieldClass(f))
	}
	return out
}
