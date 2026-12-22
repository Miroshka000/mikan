package uiserve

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

// FrameSources are the origins besides its own the admin panel may frame, for the frame-src of
// its policy (server.AddonPages): the addons' domain while there is one.
func (p *Pages) FrameSources() []string {
	name := p.d.Origins.AddonsDomain()
	if name == "" {
		return nil
	}
	return []string{anyPort(name)}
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
