package app

import (
	"net/http"
	"slices"

	"mikan/internal/panel/acme"
	"mikan/internal/panel/addons/uiserve"
	"mikan/internal/panel/tlscert"
)

// addonsOrigins are the domains the addons' pages go by (uiserve.Origins), as the panel's TLS
// answers at them now. The address follower keeps names with the settings: a change made on the
// settings page holds from the next answer, one made by the CLI within addressEvery. A
// certificate issued or run out holds at once.
type addonsOrigins struct {
	names *tlscert.BySNI
	// own keeps the certificate of the addons' domain, panel the panel's.
	own, panel *acme.Manager
}

// addonsOrigins are the domains the addons' pages go by; nil where the panel runs no server, and in
// development: the pages are then on the panel's own address alone.
func (o Options) addonsOrigins() uiserve.Origins {
	switch {
	case o.AddonsOrigins != nil:
		return o.AddonsOrigins
	case o.Names == nil || o.Certs == nil || o.AddonsCerts == nil:
		return nil
	}
	return addonsOrigins{names: o.Names, own: o.AddonsCerts, panel: o.Certs}
}

// AddonsDomain is the addons' domain while browsers trust the certificate they are shown there:
// the first of its own and the panel's that covers the name, as tlscert.BySNI picks it (a wildcard
// of the panel's covers it until it has its own).
func (o addonsOrigins) AddonsDomain() string {
	name := o.names.AddonsName()
	managers := []*acme.Manager{o.own, o.panel}
	shown := slices.IndexFunc(managers, func(m *acme.Manager) bool {
		leaf := m.Served()
		return leaf != nil && tlscert.Covers(leaf, name)
	})
	if shown < 0 || !managers[shown].Trusted() {
		return ""
	}
	return name
}

func (o addonsOrigins) PanelDomain() string { return o.names.PanelName() }

// addonsOnly is what the addons' domain serves: the addons' pages and nothing of the panel's; none
// at all without addons v3. Unlike the panel's own names it asks browsers for no
// Strict-Transport-Security: the admin panel alone opens the pages there, by https and with a
// certificate it knows they trust.
func (p *Panel) addonsOnly() http.Handler {
	if p.frames == nil {
		return http.HandlerFunc(uiserve.NoPages)
	}
	return http.HandlerFunc(p.frames.ServeDomain)
}
