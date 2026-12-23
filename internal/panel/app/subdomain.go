package app

import (
	"net"
	"net/http"
	"strings"

	"mikan/internal/panel/tlscert"
)

// subDomainRouter answers requests to the subscription domain, the one it is now or one it
// was before it changed, with the subscriptions alone: the admin panel, its API and the site
// stay on the panel's address, so the domain handed to every client leads to nothing else.
// The addons' domain, an origin of the addons' code (spec §8.6), has their pages alone and
// reaches nothing of the panel's either. It is never the panel's own name
// (settings.Address.AddonsName), which keeps the admin panel.
type subDomainRouter struct {
	names            *tlscert.BySNI
	sub, addons, all http.Handler
}

func (h subDomainRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := requestHost(r.Host)
	switch {
	case h.names.IsSub(host):
		h.sub.ServeHTTP(w, r)
	case h.names.IsAddons(host):
		h.addons.ServeHTTP(w, r)
	default:
		h.all.ServeHTTP(w, r)
	}
}

// byDomain answers the requests to the panel's domains besides its own with what is theirs
// (subDomainRouter), on whichever port they come, and the rest with all. names are nil where the panel
// runs no server: it tells no name from another.
func (p *Panel) byDomain(names *tlscert.BySNI, all http.Handler) http.Handler {
	if names == nil {
		return all
	}
	return subDomainRouter{names: names, sub: p.server.SubOnly(), addons: p.addonsOnly(), all: all}
}

// requestHost is the name of a Host header, without its port and final dot.
func requestHost(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return strings.TrimSuffix(host, ".")
}
