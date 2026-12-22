package v3consent

import (
	"cmp"
	"errors"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
)

// offer is a window at work: what the manifest asks, what the admin gives of it so far, and the
// build in force it is held against.
type offer struct {
	in      WindowInput
	tier    spec.Tier
	checked spec.Checked
	// scopes stand in the order of scopes.yaml.
	scopes   []scopeOffer
	contacts int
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
	checked, refused := spec.CheckManifest(m, spec.CheckEnv{Tier: tier, DevMode: !in.DevUntil.IsZero(), PanelFeatures: spec.PanelFeatures(),
		HostFeatures: in.HostFeatures, PanelHosts: in.PanelHosts})
	if refused != nil {
		return nil, refused
	}
	o := &offer{in: in, tier: tier, checked: checked, contacts: checked.Grant.ContactsWindowDays}
	for _, name := range spec.ScopeNames {
		i := slices.IndexFunc(checked.Grant.Permissions, func(p spec.Permission) bool { return p.Scope == name })
		if i < 0 {
			continue
		}
		asked := o.ceiling(checked.Grant.Permissions[i])
		o.scopes = append(o.scopes, scopeOffer{asked: asked, given: withoutLists(asked), optional: slices.Contains(checked.Optional, name)})
	}
	if in.Installed == nil {
		return o, nil
	}
	was, err := readBefore(*in.Installed, m.Ref, tier)
	if err != nil {
		return nil, err
	}
	o.was = was
	o.carry()
	return o, nil
}

// scope is the scope of the window by its name, nil for one it does not have.
func (o *offer) scope(name string) *scopeOffer {
	i := slices.IndexFunc(o.scopes, func(s scopeOffer) bool { return s.asked.Scope == name })
	if i < 0 {
		return nil
	}
	return &o.scopes[i]
}

// The kinds of a budget the admin sets in the window alone (budgets.yaml).
const (
	kindList  = "allowlist"
	kindRange = "range"
)

// priceMax bounds a price: the largest whole number every JSON reader has exactly.
const priceMax = 1<<53 - 1

// priceCurrencies are those the tariffs and the packages of the panel have prices in: rubles, in
// kopecks, and Telegram Stars.
var priceCurrencies = []ConsentCurrency{{Code: "RUB", Exp: 2}, {Code: "XTR", Exp: 0}}

// ceiling is the most the admin can give of a permission a manifest asks.
func (o *offer) ceiling(p spec.Permission) spec.Permission {
	p = withNumbers(p, o.tier)
	for _, l := range spec.Scopes[p.Scope].Limits {
		switch spec.Budgets[l.Name].Kind {
		case kindList:
			if p.Lists == nil {
				p.Lists = map[string][]int64{}
			}
			for _, t := range o.in.Tariffs {
				p.Lists[l.Name] = append(p.Lists[l.Name], t.ID)
			}
		case kindRange:
			if p.Ranges == nil {
				p.Ranges = map[string][]spec.PriceRange{}
			}
			for _, c := range priceCurrencies {
				p.Ranges[l.Name] = append(p.Ranges[l.Name], spec.PriceRange{Currency: c.Code, Max: priceMax})
			}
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

// withoutLists is p before the admin made a list or set a price: each list of its budgets is
// there and empty, which allows nothing.
func withoutLists(p spec.Permission) spec.Permission {
	for name := range p.Lists {
		p.Lists = put(p.Lists, name, []int64{})
	}
	for name := range p.Ranges {
		p.Ranges = put(p.Ranges, name, []spec.PriceRange{})
	}
	return p
}

// given is the grant the admin gives: his permissions, and of what the manifest contributes all
// that works with them.
func (o *offer) given() spec.Grant {
	g := o.checked.Grant
	g.ContactsWindowDays, g.Permissions = o.contacts, nil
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

// works says whether a contribution does anything with the scopes the admin gives: the holder of
// the bot is none without bot:holder, nor a subscription whose every event another scope reads. A
// point may name its scopes by a pattern, such as accounts:*, and then none of them decides alone.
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

// events are the types of the subscription the admin's scopes read.
func (o *offer) events() []string {
	return slices.DeleteFunc(slices.Clone(o.checked.Events), func(name string) bool {
		s := o.scope(spec.EventTypes[name].Scope)
		return s == nil || s.denied
	})
}

// inDevMode says whether the grant lasts as long as the developer mode of the admin (§2.8): what
// he gives holds a scope local has in the mode alone, or a contribution of such a point. An
// optional scope he does not give leaves nothing to end with the mode.
func (o *offer) inDevMode() bool {
	if !o.checked.DevMode {
		return false
	}
	runtime := o.checked.Grant.Runtime.Type
	return slices.ContainsFunc(o.scopes, func(s scopeOffer) bool {
		return !s.denied && spec.Eligible(s.given, o.tier, false, runtime) != nil
	}) || slices.ContainsFunc(o.checked.Grant.Contributes, func(path string) bool {
		return spec.Points[spec.Contributions[path].Point].DevMode
	})
}

// openedHosts are the hosts the admin entered in the settings by the form of the version (§3.3).
func (o *offer) openedHosts() []manifest.OpenedHost {
	if o.in.Installed == nil {
		return nil
	}
	return o.in.Version.Manifest.Settings.OpenedHosts(o.in.Installed.Settings)
}

// put is m with v under key and m itself left alone: the maps of a permission are shared by what
// is asked and what is given.
func put[V any](m map[string]V, key string, v V) map[string]V {
	out := make(map[string]V, len(m)+1)
	for k, old := range m {
		out[k] = old
	}
	out[key] = v
	return out
}
