package mihomo

import (
	_ "embed"

	"mikan/internal/proto"
	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
)

// base is base.yaml, the start of every built-in profile, and baseKeys its keys in the
// order of the file; sniffer is sniffer.yaml.
var (
	//go:embed base.yaml
	baseYAML []byte
	//go:embed sniffer.yaml
	snifferYAML []byte

	base, baseKeys = embeddedYAML(baseYAML)
	sniffer, _     = embeddedYAML(snifferYAML)
)

// Render is a complete client profile.
func Render(p profile.Profile, g model.GroupNames, m routing.Mode) ([]byte, error) {
	body, _, err := RenderGroups(p, g, m)
	return body, err
}

// RenderGroups is Render's profile and the built-in groups it has: X-Mikan-Sections names the
// groups of the sections as this profile does, which the routes and the own rules it was made
// with take part in.
func RenderGroups(p profile.Profile, g model.GroupNames, m routing.Mode) ([]byte, routing.Groups, error) {
	cfg, gs, err := renderConfig(p, g, m)
	if err != nil {
		return nil, routing.Groups{}, err
	}
	body, err := marshalYAML(cfg)
	return body, gs, err
}

// renderConfig is the profile Render writes: the intent of the settings as the app takes
// it (routing.Intent), written the Clash way, and the built-in groups it has.
func renderConfig(p profile.Profile, g model.GroupNames, m routing.Mode) (map[string]any, routing.Groups, error) {
	if len(p.Proxies) == 0 {
		// Groups with no proxies in them are a profile mihomo may refuse whole.
		return nil, routing.Groups{}, model.ErrNoProxies
	}
	in, routes, gs := built(p, g.WithDefaults(p.Lang), m)
	proxies := make([]map[string]any, len(p.Proxies))
	for i, x := range p.Proxies {
		proxies[i] = proxy(p, x)
	}
	groups := make([]map[string]any, len(gs.List))
	for i, gr := range gs.List {
		groups[i] = groupOf(gr)
	}
	// The panel and the nodes stay out of the tunnel whatever the admin's rules say. In the
	// blocked mode the admin's rules into the tunnel get REJECT twins as the lists' do.
	blocked := in.Mode == routing.Blocked
	pre, routedRules, tail, final := in.Sequence(p.Direct, routes, gs.Resolve)
	rt := route(routes, routedRules, gs, blocked)
	rules := append(clashRules(pre, gs, blocked), rt.rules...)
	rules = append(rules, clashRules(tail, gs, false)...)
	cfg := proto.DeepCopy(base).(map[string]any)
	dnsOf(cfg["dns"].(map[string]any), in.Resolvers())
	cfg["proxies"], cfg["proxy-groups"] = proxies, groups
	if len(rt.providers) > 0 {
		cfg["rule-providers"] = rt.providers
	}
	if !rt.geodata && in.Mode == routing.All {
		// Rules that name no geodata do not make the app download it.
		delete(cfg, "geodata-mode")
		delete(cfg, "geox-url")
	}
	if in.Tune.Sniffer {
		cfg["sniffer"] = proto.DeepCopy(sniffer)
	}
	// mihomo skips a rule whose group can't carry UDP (a proxy with udp off, picked by hand
	// or by url-test) and sends what falls through to DIRECT: past the tunnel, from the real
	// address. REJECT makes such apps fall back to TCP instead. In the "blocked" mode the
	// rest goes direct by design; its tunnel rules get their own REJECT twins (clashRules).
	last := []string{"MATCH,DIRECT"}
	if final.Kind != routing.ToDirect {
		last = []string{"MATCH," + targetName(gs, final, -1), "MATCH,REJECT"}
	}
	cfg["rules"] = append(rules, last...)
	return cfg, gs, nil
}

// built is the intent of the settings as the app takes it (an app that takes no own profile
// gets it plain), the routes of the lists its core reads, and the built-in groups over them.
func built(p profile.Profile, g model.GroupNames, m routing.Mode) (routing.Intent, []routing.Route, routing.Groups) {
	in := routing.NewIntent(m, p.Rules, p.Routes)
	if !p.App.TakesOwnProfile() {
		in = in.Plain()
	}
	routes := routing.Narrow(in.Routes, func(pr routing.Provider) bool { return takes(p, pr) })
	return in, routes, routing.BuildGroups(p.Proxies, p.Nodes, p.Sections, g, in.Servers, in.Servers.MihomoBalance(), routes, in.Own, p.Lang)
}

// The core's name in the notes of the admin panel's preview.
const core = "mihomo"

// Notes are what the built-in profile of p makes of the routing otherwise than the admin
// asked, for the admin panel's preview: a target of servers the client has none of goes to
// the main group (routing.Groups.EmptyNotes), a section's group whose name a proxy or a group
// has takes another (routing.Groups.SectionNotes). The own Clash profile t is as the admin
// wrote it: none.
func Notes(p profile.Profile, g model.GroupNames, m routing.Mode, t model.Template) []model.Note {
	if t.Core == model.CoreMihomo || len(p.Proxies) == 0 {
		return nil
	}
	_, _, gs := built(p, g.WithDefaults(p.Lang), m)
	return append(gs.EmptyNotes(core), gs.SectionNotes(core)...)
}

// groupOf is gr as a Clash proxy group.
func groupOf(gr model.Group) map[string]any {
	m := map[string]any{"name": gr.Name, "type": string(gr.Type), "proxies": gr.Members}
	if gr.Type.Tests() {
		m["url"], m["interval"] = gr.URL, gr.Interval
		if gr.Tolerance > 0 && gr.Type == model.URLTest {
			m["tolerance"] = gr.Tolerance
		}
		if gr.Strategy != "" && gr.Type == model.LoadBalance {
			m["strategy"] = gr.Strategy
		}
	}
	if gr.Hidden {
		m["hidden"] = true
	}
	return m
}

// dnsOf fills dns, the DNS of base.yaml, for a profile that resolves with r.
func dnsOf(dns map[string]any, r routing.Resolvers) {
	dns["ipv6"], dns["default-nameserver"], dns["nameserver"] = r.IPv6, r.Default, r.Nameserver
	if len(r.ProxyServer) > 0 {
		dns["proxy-server-nameserver"] = r.ProxyServer
	}
	if len(r.Policy) > 0 {
		policy := map[string]any{}
		for _, x := range r.Policy {
			policy[x.Match] = x.Servers
		}
		dns["nameserver-policy"] = policy
	}
	if !r.FakeIP {
		dns["enhanced-mode"] = "redir-host"
		delete(dns, "fake-ip-range")
	}
}

// directRules are routing.HostRules as Clash rules.
func directRules(hosts []string) []string {
	var out []string
	for _, r := range routing.HostRules(hosts) {
		out = append(out, r.Clash("DIRECT"))
	}
	return out
}

// Stub is a profile of placeholder servers named after why there are no others, in order:
// the app shows them where the servers would be. The names are unique, none the main
// group's, which main is.
func Stub(names []string, main string) []byte {
	proxies := make([]map[string]any, 0, len(names))
	for _, name := range names {
		proxies = append(proxies, map[string]any{"name": name, "type": "socks5", "server": "127.0.0.1", "port": 1})
	}
	body, _ := marshalYAML(map[string]any{
		"proxies":      proxies,
		"proxy-groups": []map[string]any{{"name": main, "type": "select", "proxies": names}},
		"rules":        []string{"MATCH," + main},
	})
	return body
}
