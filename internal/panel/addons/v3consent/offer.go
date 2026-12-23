package v3consent

import (
	"cmp"
	"errors"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
)

// offer is a window at work: what the manifest asks, what the admin gives of it so far, and the
// build in force the two are held against.
type offer struct {
	in      WindowInput
	tier    spec.Tier
	checked spec.Checked
	// scopes stand in the order of scopes.yaml.
	scopes   []scopeOffer
	contacts int
	// opened are the hosts the admin entered in the settings, by the form of the version (§3.3).
	opened []manifest.OpenedHost
	// was is the build in force, nil for a new installation.
	was *before
}

// scopeOffer is a scope of the window.
type scopeOffer struct {
	// asked is the most the admin can give: what the manifest asks with every number written out,
	// and of a list or a range, which no manifest asks, all the panel has (spec.Narrow).
	asked spec.Permission
	// given is what he gives, unless the scope is denied.
	given            spec.Permission
	optional, denied bool
	// lacks is the scope it does nothing without and he does not give: denied for that one.
	lacks string
}

// unset says whether the scope waits for the conditions of its segment: it cannot be given yet.
func (s *scopeOffer) unset() bool {
	return s.given.Objects == spec.SelectorSegment && s.given.Segment.Empty()
}

// newOffer checks the manifest of the version and lays out what it asks, with what the admin chose
// for the build in force carried over (§4.8). A manifest the panel does not install is an
// *spec.InstallError.
func newOffer(in WindowInput) (*offer, error) {
	m := in.Version.Manifest
	if m == nil {
		return nil, errors.New("v3consent: a version without its manifest")
	}
	tier := spec.Tier(in.Version.Tier)
	checked, refused := spec.CheckManifest(m, spec.CheckEnv{Tier: tier, DevMode: !in.DevUntil.IsZero(), HostBuilt: in.Build != nil,
		PanelFeatures: spec.PanelFeatures(), HostFeatures: in.HostFeatures, PanelHosts: in.PanelHosts})
	if refused != nil {
		return nil, refused
	}
	o := &offer{in: in, tier: tier, checked: checked, contacts: checked.Grant.ContactsWindowDays}
	for _, name := range spec.ScopeNames {
		if p := permissionOf(checked.Grant, name); p != nil {
			asked := o.ceiling(*p)
			o.scopes = append(o.scopes, scopeOffer{asked: asked, given: withoutLists(asked), optional: slices.Contains(checked.Optional, name)})
		}
	}
	if in.Installed == nil {
		return o, nil
	}
	o.opened = m.Settings.OpenedHosts(in.Installed.Settings)
	was, err := readBefore(*in.Installed, m.Ref, tier)
	if err != nil {
		return nil, err
	}
	o.was = was
	o.carry()
	return o, nil
}

// denyIdle leaves out the scopes that do nothing without one the admin does not give, as no grant holds
// them (spec.MissingScope): bot:notices goes with bot:holder, and comes back once he gives that one. The
// manifest has let none through here that the addon does not work without.
func (o *offer) denyIdle() {
	given := func(name string) bool {
		s := o.scope(name)
		return s != nil && !s.denied
	}
	for more := true; more; {
		more = false
		for i := range o.scopes {
			s := &o.scopes[i]
			if s.denied {
				continue
			}
			if s.lacks = spec.MissingScope(s.asked.Scope, given); s.lacks != "" {
				s.denied, more = true, true
			}
		}
	}
}

// scope is the scope of the window by its name, nil for one it does not have.
func (o *offer) scope(name string) *scopeOffer {
	i := slices.IndexFunc(o.scopes, func(s scopeOffer) bool { return s.asked.Scope == name })
	if i < 0 {
		return nil
	}
	return &o.scopes[i]
}

// permissionOf is the permission of a scope in g, nil without one.
func permissionOf(g spec.Grant, scope string) *spec.Permission {
	i := slices.IndexFunc(g.Permissions, func(p spec.Permission) bool { return p.Scope == scope })
	if i < 0 {
		return nil
	}
	return &g.Permissions[i]
}

// The kinds of a budget the admin sets in the window alone (budgets.yaml).
const (
	kindList  = "allowlist"
	kindRange = "range"
)

// priceMax bounds a price: the largest whole number every reader of JSON has exactly.
const priceMax = 1<<53 - 1

// priceCurrencies are those the tariffs and the packages of the panel have prices in: rubles, in
// kopecks, and Telegram Stars.
var priceCurrencies = []ConsentCurrency{{Code: "RUB", Exp: 2}, {Code: "XTR", Exp: 0}}

// ceiling is the most the admin can give of a permission a manifest asks. Every list of a budget
// is of tariffs, and every range of prices: a test holds budgets.yaml to that.
func (o *offer) ceiling(p spec.Permission) spec.Permission {
	p = withNumbers(p, o.tier)
	for _, l := range spec.Scopes[p.Scope].Limits {
		switch spec.Budgets[l.Name].Kind {
		case kindList:
			ids := make([]int64, 0, len(o.in.Tariffs))
			for _, t := range o.in.Tariffs {
				ids = append(ids, t.ID)
			}
			p.Lists = put(p.Lists, l.Name, ids)
		case kindRange:
			prices := make([]spec.PriceRange, 0, len(priceCurrencies))
			for _, c := range priceCurrencies {
				prices = append(prices, spec.PriceRange{Currency: c.Code, Max: priceMax})
			}
			p.Ranges = put(p.Ranges, l.Name, prices)
		}
	}
	return p
}

// withNumbers is what a manifest asks with nothing left to a default: neither the selector nor a
// number, which a grant has to name (spec.WithDefaults).
func withNumbers(p spec.Permission, tier spec.Tier) spec.Permission {
	p = spec.WithDefaults(p, tier)
	p.Objects = cmp.Or(p.Objects, spec.Scopes[p.Scope].DefaultObjects)
	return p
}

// withoutLists is p before the admin made a list or set a price: each budget of that kind is
// there and empty, which allows nothing (§4.8).
func withoutLists(p spec.Permission) spec.Permission {
	for name := range p.Lists {
		p.Lists = put(p.Lists, name, []int64{})
	}
	for name := range p.Ranges {
		p.Ranges = put(p.Ranges, name, []spec.PriceRange{})
	}
	return p
}

// put is m with v under key, m itself left as it was: what is asked and what is given share maps.
func put[V any](m map[string]V, key string, v V) map[string]V {
	out := maps.Clone(m)
	if out == nil {
		out = map[string]V{}
	}
	out[key] = v
	return out
}

// given is the grant the admin gives: his permissions, and of what the manifest contributes all
// that works with them.
func (o *offer) given() spec.Grant {
	g := o.checked.Grant
	g.ContactsWindowDays, g.Permissions = o.contacts, nil
	g.PublicChats = o.in.Installed != nil && o.in.Installed.PublicChats
	for _, s := range o.scopes {
		if !s.denied {
			g.Permissions = append(g.Permissions, s.given)
		}
	}
	g.Contributes = slices.DeleteFunc(slices.Clone(g.Contributes), func(path string) bool { return !o.works(path) })
	return g
}

// ceilings are the most the admin can give of the whole.
func (o *offer) ceilings() spec.Grant {
	g := o.checked.Grant
	g.Permissions = nil
	for _, s := range o.scopes {
		g.Permissions = append(g.Permissions, s.asked)
	}
	return g
}

// The paths of contributes the window tells more of than their title.
const (
	subscribePath = "events.subscribe"
	bundlePath    = "ui.bundle"
	pagesPath     = "ui.pages"
	paymentPath   = "payment"
)

// works says whether a contribution does anything with the scopes the admin gives: without
// bot:holder the addon is no holder of the bot, and a subscription does nothing when the scopes of
// all its events are denied. A point that names its scopes by a pattern, such as accounts:*, works
// without any one of them.
func (o *offer) works(path string) bool {
	if path == subscribePath {
		return len(o.events()) > 0
	}
	c := spec.Contributions[path]
	scopes := spec.Points[c.Point].Scopes
	if part := spec.Points[c.Point].Parts[c.Part]; part.Scopes != nil {
		scopes = part.Scopes
	}
	return !slices.ContainsFunc(scopes, func(name string) bool {
		s := o.scope(name)
		return s != nil && s.denied
	})
}

// events are the types of the subscription that the scopes the admin gives read.
func (o *offer) events() []string {
	return slices.DeleteFunc(slices.Clone(o.checked.Events), func(name string) bool {
		s := o.scope(spec.EventTypes[name].Scope)
		return s == nil || s.denied
	})
}
