package serve

import (
	"crypto/sha256"
	"encoding/json"

	"mikan/internal/sub/memo"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/xray"
)

// happAutoRouting is the happ://routing/onadd/ link of cfg's routing, or of the own Clash
// profile clash when there is one: the same for every user it is made for
// (xray.HappRoutingAuto).
func happAutoRouting(cfg Config, clash string) string {
	return autoRoutingLink("happ", cfg, clash, xray.HappRoutingOf)
}

// incyAutoRouting is happAutoRouting for INCY (xray.IncyRoutingOf).
func incyAutoRouting(cfg Config, clash string) string {
	return autoRoutingLink("incy", cfg, clash, xray.IncyRoutingOf)
}

// autoRoutings keeps the routing links made lately by what they are made of (routingKey):
// a link is the same for every user of the settings, and reading an own Clash profile for
// it on every fetch of Happ and INCY was most of their answer's work. Room for the
// settings' and each template's, in both apps' schemes.
var autoRoutings = memo.New[[sha256.Size]byte, string](64)

// routingOf is a routing link of the name, the settings and the own Clash profile, in an
// app's scheme (xray.HappRoutingOf, xray.IncyRoutingOf).
type routingOf func(name string, p profile.Profile, m routing.Mode, clash string) string

// autoRoutingLink is the link that of makes of cfg and clash in the app's scheme, made once
// for the same settings (autoRoutings).
func autoRoutingLink(scheme string, cfg Config, clash string, of routingOf) string {
	name, p := autoRouting(cfg)
	key, err := routingKey(scheme, name, p, cfg.Mode, clash)
	if err != nil {
		return of(name, p, cfg.Mode, clash) // settings JSON has no form of: made each time
	}
	if link, ok := autoRoutings.Get(key); ok {
		return link
	}
	link := of(name, p, cfg.Mode, clash)
	autoRoutings.Add(key, link)
	return link
}

// routingKey is the hash of what a routing link of the scheme is made of: the name, the
// mode, the own Clash profile and the settings of p the link reads (the admin's rules, the
// routes and the hosts kept out of the tunnel).
func routingKey(scheme, name string, p profile.Profile, m routing.Mode, clash string) ([sha256.Size]byte, error) {
	h := sha256.New()
	err := json.NewEncoder(h).Encode(struct {
		Scheme, Name string
		Mode         routing.Mode
		Clash        string
		Rules        []routing.Rule
		Routes       routing.Routes
		Direct       []string
	}{scheme, name, m, clash, p.Rules, p.Routes, p.Direct})
	return [sha256.Size]byte(h.Sum(nil)), err
}

// autoRouting is the name and the settings of the profile the panel makes.
func autoRouting(cfg Config) (string, profile.Profile) {
	name := cfg.Brand
	if name == "" {
		name = "VPN"
	}
	return name, cfg.Profile(nil)
}
