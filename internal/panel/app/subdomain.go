package app

import (
	"net"
	"net/http"
	"strings"

	"mikan/internal/panel/server"
	"mikan/internal/panel/tlscert"
)

// subDomainRouter answers requests to the subscription domain, the one it is now or one it
// was before it changed, with the subscriptions alone: the admin panel, its API and the site
// stay on the panel's address, so the domain handed to every client leads to nothing else.
// The addons' domain, an origin of the addons' code (spec §8.6), reaches nothing of the
// panel's either: every path there gets the plain 404 until the addons' pages are served. It
// is never the panel's own name (settings.Address.AddonsName), which keeps the admin panel.
type subDomainRouter struct {
	names    *tlscert.BySNI
	sub, all http.Handler
}

func (h subDomainRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := requestHost(r.Host)
	switch {
	case h.names.IsSub(host):
		h.sub.ServeHTTP(w, r)
	case h.names.IsAddons(host):
		server.SecurityHeaders(w.Header())
		server.NotFound(w)
	default:
		h.all.ServeHTTP(w, r)
	}
}

// requestHost is the name of a Host header, without its port and final dot.
func requestHost(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return strings.TrimSuffix(host, ".")
}
