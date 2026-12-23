package uiserve

import "golang.org/x/net/publicsuffix"

// Origins are the domains the addons' pages go by, asked for every answer: one saved, or a
// certificate lost, holds from the next one. The names are lower-case, without the final dot.
type Origins interface {
	// AddonsDomain is the addons' domain (§8.7) while the panel serves a certificate browsers
	// trust for it, "" otherwise: a frame of a domain they do not trust stays blank.
	AddonsDomain() string
	// PanelDomain is the panel's domain, "" while it is reached at its address alone.
	PanelDomain() string
}

// noOrigins are a panel's without an addons' domain: its pages are on the fallback path alone.
type noOrigins struct{}

func (noOrigins) AddonsDomain() string { return "" }
func (noOrigins) PanelDomain() string  { return "" }

// anyPort is https on name at any port: a proxy may show the panel on another one than its own.
func anyPort(name string) string { return "https://" + name + ":*" }

// FrameSources is what the admin panel may frame besides its own origin, for the frame-src of its
// policy (server.AddonPages): the files of the bundles on the addons' domain while there is one. A
// frame goes elsewhere by itself, and whatever else answers at that name is no addon's signed page.
func (p *Pages) FrameSources() []string {
	name := p.d.Origins.AddonsDomain()
	if name == "" {
		return nil
	}
	return []string{anyPort(name) + domainPrefix}
}

// domainAncestors are who frames the files on the addons' domain: the admin panel at the
// panel's domain, which alone frames them there (FrameURL).
func (p *Pages) domainAncestors() string {
	name := p.d.Origins.PanelDomain()
	if name == "" {
		return "'none'"
	}
	return anyPort(name)
}

// ofOneSite: a browser holds the addons' domain and the panel's for one site, so that a request of
// the admin panel to the addons' domain is same-site, and one of an addon's page, whose origin is
// opaque, is not.
func (p *Pages) ofOneSite() bool {
	addons, errAddons := publicsuffix.EffectiveTLDPlusOne(p.d.Origins.AddonsDomain())
	panel, errPanel := publicsuffix.EffectiveTLDPlusOne(p.d.Origins.PanelDomain())
	return errAddons == nil && errPanel == nil && addons == panel
}
