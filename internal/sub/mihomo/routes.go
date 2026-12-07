package mihomo

import (
	"mikan/internal/sub/apps"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
)

// takes says whether the app's core reads a list: a mihomo core known to (App.Core of
// another family is that core's version, Happ's xray).
func takes(p profile.Profile, pr routing.Provider) bool {
	mihomo := p.App.Family == "" || p.App.Family == apps.FamilyMihomo
	return !pr.Since.Known() || mihomo && p.App.Core.Known() && p.App.Core.AtLeast(pr.Since)
}

// routed is what the routes add to a profile.
type routed struct {
	providers map[string]any
	rules     []string
	geodata   bool // a GEOSITE or GEOIP rule: the app needs mihomo's geodata
}

// route writes the routes (narrowed to the lists the app takes) and their rules (the
// routed of routing.Intent.Sequence, to their groups); blocked is the mode of the blocked
// lists.
func route(routes []routing.Route, rules []routing.Rule, gs routing.Groups, blocked bool) routed {
	out := routed{providers: map[string]any{}}
	for _, r := range routes {
		for _, pr := range r.Lists {
			ext := pr.Format
			if ext == "" {
				ext = "yaml"
			}
			// Through the tunnel: GitHub is slow or cut off where the VPN is needed.
			out.providers[pr.Name] = map[string]any{"type": "http", "behavior": pr.Behavior, "format": pr.Format, "url": pr.URL,
				"path": "./ruleset/" + pr.Name + "." + ext, "interval": 86400, "proxy": gs.Main}
		}
	}
	for _, r := range rules {
		for _, m := range r.When {
			out.geodata = out.geodata || m.Type == "GEOSITE" || m.Type == "GEOIP"
		}
	}
	out.rules = clashRules(rules, gs, blocked)
	// The lists of the blocked mode name sites by GEOSITE too.
	out.geodata = out.geodata || blocked
	return out
}

// targetName is where t, of route i (-1: of no route), goes in a Clash profile: a policy or
// a group.
func targetName(gs routing.Groups, t routing.Target, i int) string {
	switch t.Kind {
	case routing.ToDirect:
		return "DIRECT"
	case routing.ToReject:
		return "REJECT"
	case routing.ToDrop:
		return "REJECT-DROP"
	}
	return gs.Of(t, i)
}

// clashRules are rules as a Clash profile writes them, to their groups (targetName), each
// rule into the tunnel followed by a REJECT twin when twins says so (the blocked mode). mihomo
// skips a rule whose group cannot carry UDP (a proxy with udp off), and the profile of the
// blocked mode ends with MATCH,DIRECT: QUIC to a site sent into the tunnel would go out from
// the real address. The twin, of the same conditions, a logic rule's too, stops it there,
// and the app falls back to TCP through the tunnel.
func clashRules(rules []routing.Rule, gs routing.Groups, twins bool) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.Clash(targetName(gs, r.To, -1)))
		switch r.To.Kind {
		case routing.ToDirect, routing.ToReject, routing.ToDrop: // past the tunnel or nowhere
		default:
			if twins {
				out = append(out, r.Clash("REJECT"))
			}
		}
	}
	return out
}
