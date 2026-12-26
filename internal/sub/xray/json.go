package xray

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/sub/apps"
	"mikan/internal/sub/build"
	"mikan/internal/sub/mihomo"
	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
)

// The xray JSON profile is for the apps that run whole xray-core configs (apps.XrayJSON):
// a list of configs in place of share links, so that the panel's routing, DNS and
// automatic choice reach them. The list is the user's choice of a server: first a config
// per automatic group (the automatic choice, the countries, the ones of an own Clash
// profile), each a balancer xray tests the servers with, then a config per server. A
// config holds what it needs of the others: the servers its rules send a service to, and
// the balancers they name. An own xray template makes its list its own way (Template).

// The local proxies of a config, where the apps send what they tunnel.
const (
	socksPort = 10808
	httpPort  = 10809
)

// Render is the xray JSON profile of p made of the template t: an own xray one as the admin
// wrote it (Template), an own Clash one read as xray can, the panel's routing for none. Its
// rules and DNS name only the categories every usual geodata has (routing.Common): an app
// runs the config with the geo files it has at the moment, and one it lacks fails the whole
// config. runetfreedom's files, which the routing profile names, come later if ever (a first
// fetch, a 90 MB download that may break off), and an app may cut its files down.
// model.ErrNoProxies when xray carries none of p's proxies; a template that does not render
// for p is a *model.TemplateError, and the caller decides what goes out in its place.
func Render(p profile.Profile, g model.GroupNames, m routing.Mode, t model.Template) ([]byte, error) {
	if t.Core == model.CoreXray {
		return Template(p, t.Body)
	}
	pl, err := planOf(p, g, m, t)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(pl.configs(), "", "  ")
}

// RenderServed renders the xray JSON profile of p made of t and returns the proxies the
// generated configs actually carry, named with their sections' prefixes.
func RenderServed(p profile.Profile, g model.GroupNames, m routing.Mode, t model.Template) ([]byte, []model.Proxy, error) {
	if t.Core == model.CoreXray {
		return TemplateServed(p, t.Body)
	}
	pl, err := planOf(p, g, m, t)
	if err != nil {
		return nil, nil, err
	}
	body, err := json.MarshalIndent(pl.configs(), "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return body, Carried(build.Prefixed(p.Proxies, p.Sections)), nil
}

// Notes are what xray makes of the groups of p's profile it cannot carry as they are
// (Balance), for the admin panel's preview: of the own Clash profile t, or of the built-in
// groups, and of the targets of servers among these that xray carries none of (their rules
// go to the main group). The main group is no select in xray: its choices are the app's list
// of configs. An own xray template has its balancers as the admin wrote them: no notes.
func Notes(p profile.Profile, g model.GroupNames, m routing.Mode, t model.Template) []model.Note {
	if t.Core == model.CoreXray {
		return nil
	}
	pl, err := planOf(p, g, m, t)
	if err != nil {
		return nil
	}
	var out []model.Note
	for _, n := range Balance(pl.groups, pl.names(), pl.servers).Notes {
		if !pl.choice[n.Subject] {
			out = append(out, n)
		}
	}
	return append(out, pl.empty...)
}

// Dropped are what xray leaves out of p's profile as Render makes it, for the admin panel's
// preview: the proxies it cannot carry (proxy_unsupported), the fingerprint it replaces for a
// REALITY server that lets in only the post-quantum key exchange (fingerprint_mlkem,
// proto.RealityFingerprint), the conditions it has no form of or that go to a group it has
// none of (rule_unsupported), the lists it has no categories for (list_unsupported), the
// categories the usual geodata lacks (category_missing, routing.Common) and the DNS policies
// of no name it can read (dns_policy_unsupported). A policy's key that loses only some of its
// names is not told. An own xray template is as the admin wrote it: none.
func Dropped(p profile.Profile, g model.GroupNames, m routing.Mode, t model.Template) []model.Note {
	if t.Core == model.CoreXray {
		return nil
	}
	var out []model.Note
	for _, x := range p.Proxies {
		if _, ok := outbound(x, "", false); !ok {
			out = append(out, note(x.Name, "proxy_unsupported"))
		} else if _, replaced := x.TLS.RealityFingerprint(); replaced {
			out = append(out, note(x.Name, "fingerprint_mlkem"))
		}
	}
	// Of none xray carries (model.ErrNoProxies) the proxies are all there is to tell.
	pl, err := planOf(p, g, m, t)
	if err != nil {
		return out
	}
	out = append(out, pl.dropped...)
	// A rule to a group xray has none of goes, as in sing-box (a chain through REJECT).
	refs := Balance(pl.groups, pl.names(), pl.servers).Refs
	for _, r := range pl.rules {
		if _, ok := refs[r.to.Group]; r.to.Kind == routing.ToGroup && !ok && !pl.choice[r.to.Group] {
			if n := note(routing.Rule{When: r.when}.Clash(r.to.Group), "rule_unsupported"); !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	for _, x := range pl.dns.Policy {
		if len(policyDomains(x.Match, routing.Common)) == 0 {
			out = append(out, note(x.Match, "dns_policy_unsupported"))
		}
	}
	return out
}

// note is what xray left out of the subject: a code of model.Note, the preview's words.
func note(subject, code string) model.Note {
	return model.Note{Core: core, Subject: subject, Code: code}
}

// plan is what the configs are made of, whether of the panel's routing or of an own profile.
type plan struct {
	outbounds []tagged
	groups    []model.Group // of the proxies' names
	rules     []rule
	final     routing.Target // where what no rule takes goes
	resolve   bool           // a rule matches an IP the app resolves a name for
	dns       routing.Resolvers
	servers   routing.Servers
	// choice are the names of the main group, which stands for the user's choice: in each
	// config it goes to the config's own server or balancer.
	choice map[string]bool
	// picks are the main group's choices (its members, or itself when it is no select), the
	// automatic ones of which get a config.
	picks []string
	// dropped are the conditions xray has no form of, for the preview (Dropped).
	dropped []model.Note
	// empty are the built-in groups' targets of servers the client has none of xray carries
	// (routing.Groups.Empty), for the preview (Notes).
	empty []model.Note
}

// drop tells the preview of the conditions xray left out, once: of the first one it has no
// form of (unmatched), a list it has no categories for, a category the usual geodata lacks,
// the logic condition or the plain one; of none, the conditions together (two on one field).
func (pl *plan) drop(when []routing.Match) {
	subject, code := strings.TrimSuffix(routing.Rule{When: when}.Clash(""), ","), "rule_unsupported"
	if m, ok := unmatched(when); ok {
		switch subject = m.Type + "," + m.Value; m.Type {
		case "RULE-SET":
			subject, code = m.Value, "list_unsupported"
		case "GEOSITE", "GEOIP": // lan is always there
			subject, code = strings.ToLower(m.Type)+":"+strings.ToLower(strings.TrimSpace(m.Value)), "category_missing"
		case routing.LogicOr, routing.LogicNot:
			subject = m.Cond()
		}
	}
	if n := note(subject, code); !slices.Contains(pl.dropped, n) {
		pl.dropped = append(pl.dropped, n)
	}
}

// unmatched is the first of the conditions xray has no form of, an AND looked into: an OR or a
// NOT, or a plain one matchOf has none for with the usual geodata.
func unmatched(when []routing.Match) (routing.Match, bool) {
	for _, m := range when {
		switch m.Type {
		case routing.LogicAnd:
			if x, ok := unmatched(m.Of); ok {
				return x, true
			}
		case routing.LogicOr, routing.LogicNot:
			return m, true
		default:
			if matchOf(m, routing.Common) == nil {
				return m, true
			}
		}
	}
	return routing.Match{}, false
}

// tagged is a proxy with its outbound. Balancers select outbounds by the prefix of their
// tags, so the tags are numbered to one width: no tag begins with another.
type tagged struct {
	name, tag string
	// shown is the name its config of the list goes by: name with its section's prefix
	// (build.Prefixed). The groups and the asks know it by name.
	shown string
	out   map[string]any
}

// rule is a rule as xray carries it: one xray rule or two of the fields, to the target.
type rule struct {
	fields []map[string]any
	to     routing.Target
	when   []routing.Match // the conditions, for the preview
}

// planOf is the plan of the own Clash profile t for p, or of the panel's routing when t is
// none (or of another core's).
func planOf(p profile.Profile, g model.GroupNames, m routing.Mode, t model.Template) (plan, error) {
	g = g.WithDefaults(p.Lang)
	outs, carried := outboundsOf(p)
	if len(outs) == 0 {
		return plan{}, model.ErrNoProxies
	}
	// The groups are made of what xray carries: a group of nothing else is none.
	p.Proxies = carried
	if t.Core != model.CoreMihomo {
		return builtin(p, g, m, outs), nil
	}
	// The profile as a current mihomo would get it, as for sing-box: the rules of every list,
	// the ones xray has a form of are kept.
	p.App = apps.App{}
	parts, err := mihomo.TemplateParts(p, t.Body)
	if err != nil {
		return plan{}, err
	}
	return clashPlan(parts, g, outs, p.Routes.Servers), nil
}

// outboundsOf are the outbounds of the proxies of p xray carries, tagged and shown with their
// sections' prefixes, and those proxies, for p's app (App.TakesFragmentMask).
func outboundsOf(p profile.Profile) (outs []tagged, carried []model.Proxy) {
	width := len(strconv.Itoa(len(p.Proxies)))
	mask := p.App.TakesFragmentMask()
	shown := build.Prefixed(p.Proxies, p.Sections)
	for i, x := range p.Proxies {
		tag := fmt.Sprintf("proxy-%0*d", width, len(outs)+1)
		if o, ok := outbound(x, tag, mask); ok {
			outs = append(outs, tagged{name: x.Name, shown: shown[i].Name, tag: tag, out: o})
			carried = append(carried, x)
		}
	}
	return outs, carried
}

// builtin is the plan of the panel's routing: the intent with what xray can match of it,
// and the built-in groups over it.
func builtin(p profile.Profile, g model.GroupNames, m routing.Mode, outs []tagged) plan {
	// The blocked mode is made of runetfreedom's lists of what is blocked, which the usual
	// geodata lacks: the configs get RU direct, as the apps that take no rule lists do
	// (Intent.Plain).
	if m == routing.Blocked {
		m = routing.RUDirect
	}
	in := routing.NewIntent(m, p.Rules, p.Routes)
	// A route keeps the conditions xray matches; one of none makes no rule and no group.
	var routes []routing.Route
	var left plan // of the conditions left out, for the preview
	for _, r := range in.Routes {
		var keep []routing.Match
		for _, x := range r.Rules {
			if fields([]routing.Match{x}, routing.Common) != nil {
				keep = append(keep, x)
			} else {
				left.drop([]routing.Match{x})
			}
		}
		if len(keep) > 0 {
			r.Rules, r.Lists = keep, nil
			routes = append(routes, r)
		}
	}
	// An own rule xray has no form of makes no group either.
	own := slices.DeleteFunc(slices.Clone(in.Own), func(r routing.Rule) bool { return fields(r.When, routing.Common) == nil })
	// The sections have no groups here: the list of configs names their servers with their prefixes.
	gs := routing.BuildGroups(p.Proxies, p.Nodes, nil, g, in.Servers, in.Servers.XrayBalance(), routes, own, p.Lang)
	pl := plan{outbounds: outs, groups: gs.List, dns: in.Resolvers(), servers: in.Servers,
		choice: map[string]bool{g.Main: true, model.AliasGroup: true}, dropped: left.dropped, empty: gs.EmptyNotes(core)}
	pre, routed, tail, final := in.Sequence(p.Direct, routes, gs.Resolve)
	for _, part := range [][]routing.Rule{pre, routed, tail} {
		for _, r := range part {
			pl.add(r.When, r.To)
		}
	}
	pl.final = final
	if len(outs) > 1 {
		pl.picks = gs.List[0].Members
	}
	return pl
}

// clashPlan is the plan of an own Clash profile: its rules up to the first MATCH, its groups
// and DNS. Its main group is the one MATCH goes to, else the panel's main group by name,
// else its first.
func clashPlan(parts mihomo.Parts, g model.GroupNames, outs []tagged, s routing.Servers) plan {
	// What no rule takes goes direct in mihomo.
	pl := plan{outbounds: outs, groups: parts.Groups, dns: parts.DNS, servers: s, final: routing.Target{Kind: routing.ToDirect}}
	for _, r := range parts.Rules {
		if len(r.When) == 0 {
			pl.final = r.To
			break
		}
		pl.add(r.When, r.To)
	}
	byName := func(name string) (model.Group, bool) {
		i := slices.IndexFunc(parts.Groups, func(x model.Group) bool { return x.Name == name })
		if i < 0 {
			return model.Group{}, false
		}
		return parts.Groups[i], true
	}
	main, ok := byName(pl.final.Group)
	if pl.final.Kind != routing.ToGroup || !ok {
		if main, ok = byName(g.Main); !ok && len(parts.Groups) > 0 {
			main, ok = parts.Groups[0], true
		}
	}
	if !ok {
		return pl
	}
	pl.choice = map[string]bool{main.Name: true}
	// A select group goes to its first member, so one that starts with the main group (the
	// PROXY alias, a service sent to [PROXY, DIRECT]) follows the config's choice as well,
	// not the main group's first server.
	for grown := true; grown; {
		grown = false
		for _, gr := range parts.Groups {
			if gr.Type == model.Select && len(gr.Members) > 0 && pl.choice[gr.Members[0]] && !pl.choice[gr.Name] {
				pl.choice[gr.Name], grown = true, true
			}
		}
	}
	pl.picks = []string{main.Name}
	if main.Type == model.Select {
		pl.picks = main.Members
	}
	return pl
}

// add is a rule of the conditions to t, when xray matches them.
func (pl *plan) add(when []routing.Match, t routing.Target) {
	f := fields(when, routing.Common)
	if f == nil {
		pl.drop(when)
		return
	}
	pl.rules = append(pl.rules, rule{fields: f, to: t, when: when})
	pl.resolve = pl.resolve || resolves(when, routing.Common)
}

// names are the proxies xray carries, by the names the groups hold.
func (pl plan) names() map[string]bool {
	out := make(map[string]bool, len(pl.outbounds))
	for _, o := range pl.outbounds {
		out[o.name] = true
	}
	return out
}

// configs are the configs of the list: the automatic groups among the main group's choices
// (a group that is a balancer of its own, not a select of one), then the servers, each by
// the name it is shown by.
func (pl plan) configs() []map[string]any {
	b := pl.balancing()
	var out []map[string]any
	for _, name := range pl.picks {
		if r, ok := b.Refs[name]; ok && r.Balancer && r.Tag == name {
			out = append(out, pl.config(name, r, b))
		}
	}
	for _, o := range pl.outbounds {
		out = append(out, pl.config(o.shown, Ref{Tag: o.tag}, b))
	}
	return out
}

// balancing is the groups as xray carries them, by the outbounds' tags.
func (pl plan) balancing() Balancing {
	b := Balance(pl.groups, pl.names(), pl.servers)
	tag := map[string]string{}
	for _, o := range pl.outbounds {
		tag[o.name] = o.tag
	}
	retag := func(s string) string {
		if t, ok := tag[s]; ok {
			return t
		}
		return s
	}
	tags := func(l []string) []string {
		out := make([]string, len(l))
		for i, s := range l {
			out[i] = retag(s)
		}
		return out
	}
	for i, x := range b.Balancers {
		x.Selector, x.FallbackTag = tags(x.Selector), retag(x.FallbackTag)
		b.Balancers[i] = x
	}
	for name, r := range b.Refs {
		if !r.Balancer {
			b.Refs[name] = Ref{Tag: retag(r.Tag)}
		}
	}
	dialers := make(map[string]string, len(b.Dialers))
	for p, d := range b.Dialers {
		dialers[retag(p)] = retag(d)
	}
	b.Dialers = dialers
	return b
}

// config is the whole config of the choice: the main group goes to it, named name.
func (pl plan) config(name string, choice Ref, b Balancing) map[string]any {
	via := func(group string) (Ref, bool) {
		if pl.choice[group] {
			return choice, true
		}
		r, ok := b.Refs[group]
		return r, ok
	}
	to := func(t routing.Target) (Ref, bool) {
		switch t.Kind {
		case routing.ToDirect:
			return Ref{Tag: directTag}, true
		case routing.ToReject, routing.ToDrop:
			return Ref{Tag: blockTag}, true
		case routing.ToGroup:
			return via(t.Group)
		}
		return choice, true
	}
	dns, rules := dnsOf(pl.dns, routing.Common, via, choice)
	// The apps' own queries go to xray's DNS, after its own queries went out above.
	rules = append(rules, map[string]any{"port": "53", "outboundTag": dnsOutTag})
	for _, r := range pl.rules {
		ref, ok := to(r.to)
		if !ok {
			continue // a group xray has none of
		}
		for _, f := range r.fields {
			rules = append(rules, withRef(f, ref))
		}
	}
	final, ok := to(pl.final)
	if !ok {
		final = choice
	}
	// xray sends what no rule takes to the first outbound: the last rule takes it all.
	rules = once(append(rules, withRef(map[string]any{"network": "tcp,udp"}, final)))

	used, balancers := uses(rules, b)
	outbounds := []map[string]any{}
	if !choice.Balancer {
		for _, o := range pl.outbounds {
			if o.tag == choice.Tag {
				outbounds = append(outbounds, dialing(o.out, b.Dialers[o.tag]))
			}
		}
	}
	for _, o := range pl.outbounds {
		if used[o.tag] && o.tag != choice.Tag {
			outbounds = append(outbounds, dialing(o.out, b.Dialers[o.tag]))
		}
	}
	outbounds = withFragments(outbounds, map[string]bool{directTag: true, blockTag: true, dnsOutTag: true})
	outbounds = append(outbounds,
		map[string]any{"tag": directTag, "protocol": "freedom"},
		map[string]any{"tag": blockTag, "protocol": "blackhole"},
		map[string]any{"tag": dnsOutTag, "protocol": "dns"})
	strategy := "AsIs"
	if pl.resolve {
		strategy = "IPIfNonMatch"
	}
	rt := map[string]any{"domainStrategy": strategy, "rules": rules}
	if len(balancers) > 0 {
		rt["balancers"] = balancers
	}
	sniff := map[string]any{"enabled": true, "destOverride": []string{"http", "tls", "quic"}}
	out := map[string]any{
		"remarks": name,
		"log":     map[string]any{"loglevel": "warning"},
		"dns":     dns,
		"inbounds": []map[string]any{
			{"tag": "socks", "protocol": "socks", "listen": "127.0.0.1", "port": socksPort, "settings": map[string]any{"auth": "noauth", "udp": true}, "sniffing": sniff},
			{"tag": "http", "protocol": "http", "listen": "127.0.0.1", "port": httpPort, "sniffing": sniff},
		},
		"outbounds": outbounds,
		"routing":   rt,
	}
	observe(out, balancers, b)
	return out
}

// dnsOutTag is the outbound that answers the apps' queries with xray's DNS.
const dnsOutTag = "dns-out"

// once leaves out the rules of the conditions of a rule before them: xray takes the first
// rule that matches, so they would never be reached (a service and a list of one category).
func once(rules []map[string]any) []map[string]any {
	seen := map[string]bool{}
	out := rules[:0]
	for _, r := range rules {
		when := make(map[string]any, len(r))
		for k, v := range r {
			if k != "outboundTag" && k != "balancerTag" {
				when[k] = v
			}
		}
		key, _ := json.Marshal(when)
		if !seen[string(key)] {
			seen[string(key)] = true
			out = append(out, r)
		}
	}
	return out
}

// uses are the outbounds the rules send to, the ones of the balancers they name, the ones
// the chains' proxies among them dial through, and the balancers in the order Balance made
// them.
func uses(rules []map[string]any, b Balancing) (map[string]bool, []Balancer) {
	used, named := map[string]bool{}, map[string]bool{}
	for _, r := range rules {
		if t, ok := r["outboundTag"].(string); ok {
			used[t] = true
		}
		if t, ok := r["balancerTag"].(string); ok {
			named[t] = true
		}
	}
	var balancers []Balancer
	for _, x := range b.Balancers {
		if named[x.Tag] {
			balancers = append(balancers, x)
			for _, t := range x.Selector {
				used[t] = true
			}
		}
	}
	for t := range used {
		for d := b.Dialers[t]; d != "" && !used[d]; d = b.Dialers[d] {
			used[d] = true
		}
	}
	return used, balancers
}

// dialing is the outbound o dialing through the outbound dialer, of the hop before it in a
// chain: a copy, as every config shares o; o itself for no dialer.
func dialing(o map[string]any, dialer string) map[string]any {
	if dialer == "" {
		return o
	}
	out := make(map[string]any, len(o))
	for k, v := range o {
		out[k] = v
	}
	ss := map[string]any{}
	if old, ok := o["streamSettings"].(map[string]any); ok {
		for k, v := range old {
			ss[k] = v
		}
	}
	sock := map[string]any{}
	if old, ok := ss["sockopt"].(map[string]any); ok {
		for k, v := range old {
			sock[k] = v
		}
	}
	sock["dialerProxy"] = dialer
	ss["sockopt"] = sock
	// Its hello goes inside the dialer's tunnel, past any DPI: it is not split, as the
	// dialerProxy of a freedom outbound that splits is replaced the same way (outbound).
	if fm, ok := ss["finalmask"].(map[string]any); ok && fm["tcp"] != nil {
		rest := map[string]any{}
		for k, v := range fm {
			if k != "tcp" {
				rest[k] = v
			}
		}
		if len(rest) > 0 {
			ss["finalmask"] = rest
		} else {
			delete(ss, "finalmask")
		}
	}
	out["streamSettings"] = ss
	return out
}

// observe tests the outbounds of the balancers a config has: the observatory for leastPing,
// the burst one for leastLoad, with Balance's address and interval.
func observe(cfg map[string]any, balancers []Balancer, b Balancing) {
	var ping, load []string
	for _, x := range balancers {
		switch x.Strategy.Type {
		case routing.XrayLeastPing:
			ping = append(ping, x.Selector...)
		case routing.XrayLeastLoad:
			load = append(load, x.Selector...)
		}
	}
	subjects := func(l []string) []string {
		slices.Sort(l)
		return slices.Compact(l)
	}
	if o := b.Observatory; o != nil && len(ping) > 0 {
		x := *o
		x.SubjectSelector = subjects(ping)
		cfg["observatory"] = x
	}
	if o := b.BurstObservatory; o != nil && len(load) > 0 {
		x := *o
		x.SubjectSelector = subjects(load)
		cfg["burstObservatory"] = x
	}
}
