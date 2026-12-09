package mihomo

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
)

// An own Clash template (model.CoreMihomo, a subscription template of the admin's): a
// mihomo config without the servers. The panel puts the user's proxies under proxies, and
// fills a group that asks for them:
//
//   - include-all-proxies: true (or include-all) takes every proxy of the user; filter,
//     exclude-filter and exclude-type narrow them, as mihomo itself does;
//   - mikan: {nodes: [...], types: [...], sections: [...], filter: ...} takes the proxies of
//     those nodes (by the name the panel shows, or the id), of those types (vless, hysteria2…),
//     of those sections (by name or id; 0: of none) and of the names the filter matches, as a
//     JSON template's group does (model.Ask); a key it does not know is refused.
//
// Next to proxy-providers, include-all in a group the panel fills leaves mihomo only the
// providers (include-all-providers), and a group that keeps providers (that or use) keeps
// filter, exclude-filter and exclude-type for their proxies.
//
// The panel lists the proxies in the group itself, so every core gets the same groups, and
// a group left with none for an app gets REJECT: closed, not open. The panel's and the
// nodes' hosts go direct ahead of the admin's rules, whatever they say.

// templateErr is a template that would break the profiles (model.TemplateError).
func templateErr(code, detail string) error { return model.TemplateErr(code, detail) }

func parseProfileTemplate(src string) (map[string]any, error) {
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		return nil, templateErr("template_yaml", yamlLine(err))
	}
	if cfg == nil {
		return nil, templateErr("template_empty", "")
	}
	return cfg, nil
}

// yamlLine keeps the line of a YAML error, the part an admin can act on.
func yamlLine(err error) string {
	s := err.Error()
	if m := yamlErrorLine.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

var yamlErrorLine = regexp.MustCompile(`line (\d+)`)

// Template renders the admin's template for p, and the panel's proxies in it.
func Template(p profile.Profile, src string) ([]byte, []model.Proxy, error) {
	cfg, in, err := templateConfig(p, src)
	if err != nil {
		return nil, nil, err
	}
	body, err := marshalYAML(cfg)
	return body, in, err
}

// templateConfig is the profile Template renders, and the panel's proxies in it.
func templateConfig(p profile.Profile, src string) (map[string]any, []model.Proxy, error) {
	cfg, err := parseProfileTemplate(src)
	if err != nil {
		return nil, nil, err
	}
	return filledConfig(cfg, p)
}

// filledConfig is the template cfg with p's proxies in it, checked for p.
func filledConfig(cfg map[string]any, p profile.Profile) (map[string]any, []model.Proxy, error) {
	if len(p.Proxies) == 0 {
		return nil, nil, model.ErrNoProxies
	}
	// Checked again for this user: their inbounds and app may leave a group the template
	// names a member of empty, and mihomo refuses a profile with a missing member.
	in, err := fillTemplate(cfg, p)
	if err != nil {
		return nil, nil, err
	}
	if err := checkFilled(cfg, p); err != nil {
		return nil, nil, err
	}
	return cfg, in, nil
}

// fillTemplate puts p's proxies into the template cfg and returns those that went in: a
// proxy of the template's own by the same name stays in its place.
func fillTemplate(cfg map[string]any, p profile.Profile) ([]model.Proxy, error) {
	own, _ := cfg["proxies"].([]any)
	taken := map[string]bool{}
	for _, x := range own {
		if m, ok := x.(map[string]any); ok {
			taken[str(m["name"])] = true
		}
	}
	proxies := append([]any{}, own...)
	var names []model.Proxy
	for _, x := range p.Proxies {
		if taken[x.Name] {
			continue // the template's own proxy of that name stays
		}
		proxies = append(proxies, proxy(p, x))
		names = append(names, x)
	}
	cfg["proxies"] = proxies
	pp, _ := cfg["proxy-providers"].(map[string]any)
	providers := len(pp) > 0
	groups, _ := cfg["proxy-groups"].([]any)
	for _, g := range groups {
		if m, ok := g.(map[string]any); ok {
			if err := fillGroup(m, p.Nodes, p.Sections, names, providers); err != nil {
				return nil, err
			}
		}
	}
	rules, _ := cfg["rules"].([]any)
	out := []any{}
	for _, r := range directRules(p.Direct) {
		out = append(out, r)
	}
	out = append(out, rules...)
	// mihomo skips a rule whose group cannot carry UDP and sends what falls through to
	// DIRECT, past the tunnel: REJECT makes such apps fall back to TCP.
	if n := len(out); n > 0 {
		if last := str(out[n-1]); strings.HasPrefix(last, "MATCH,") && last != "MATCH,DIRECT" && !strings.HasPrefix(last, "MATCH,REJECT") {
			out = append(out, "MATCH,REJECT")
		}
	}
	cfg["rules"] = out
	return names, nil
}

// fillGroup puts the user's proxies the group asks for into it, of nodes and sections by
// the names and ids it gives.
func fillGroup(g map[string]any, nodes []model.Node, sections []model.Section, ps []model.Proxy, providers bool) error {
	all := g["include-all-proxies"] == true || g["include-all"] == true && !providers
	v, asks := g["mikan"]
	if !all && !asks {
		return nil
	}
	pick := ps
	if asks {
		var err error
		if pick, err = asked(v, nodes, sections, ps); err != nil {
			return templateErr("template_ask", str(g["name"]))
		}
	}
	f, ok := filterOf(g)
	if !ok {
		// A pattern Go cannot read (mihomo's regexp2 knows more): mihomo applies it itself,
		// but then it cannot know which nodes "mikan" picked, and the group would take every
		// server of the user.
		if asks {
			return templateErr("template_filter", str(g["name"]))
		}
		return nil
	}
	members, _ := g["proxies"].([]any)
	list := append([]any{}, members...)
	for _, x := range pick {
		if f.takes(x) {
			list = append(list, x.Name)
		}
	}
	g["proxies"] = settled(g, list, providers)
	return nil
}

// settled takes the asks out of the group g once the panel listed its proxies, and is the
// list of members g keeps, of which list has the panel's.
func settled(g map[string]any, list []any, providers bool) []any {
	delete(g, "mikan")
	delete(g, "include-all-proxies")
	switch {
	case !providers:
		delete(g, "include-all")
	case g["include-all"] == true:
		// include-all would also take every proxy of the user, past the panel's choice:
		// mihomo is left only the providers.
		delete(g, "include-all")
		g["include-all-providers"] = true
	}
	// A group that keeps providers keeps its filters: mihomo applies them to the providers'
	// proxies, and those the panel listed pass them already. Nor is it left empty: REJECT
	// would only become what it picks first.
	if g["use"] == nil && (!providers || g["include-all-providers"] != true) {
		for _, k := range []string{"filter", "exclude-filter", "exclude-type"} {
			delete(g, k)
		}
		if len(list) == 0 {
			list = []any{"REJECT"}
		}
	}
	return list
}

// asked are the proxies of ps the group's "mikan" v takes (model.Ask: the nodes, the types as
// mihomo names them, a filter; a list left out takes every one). An error for one that is no
// Ask, as the JSON templates' are read: a typo in a key must not widen the group to every
// server.
func asked(v any, nodes []model.Node, sections []model.Section, ps []model.Proxy) ([]model.Proxy, error) {
	ask, ok := model.ReadAsk(v, nil)
	if !ok {
		return nil, errors.New("not an ask")
	}
	return ask.Take(ps, nodes, sections)
}

func list(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			out = append(out, str(e))
		}
	case string:
		out = append(out, x)
	case int:
		out = append(out, strconv.Itoa(x))
	}
	return out
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// policies are mihomo's own targets.
var policies = []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE"}

// CheckTemplate finds what would break the profiles made of src for p: YAML that does
// not parse, a proxy without a name or with one taken, a group that lists a member nobody
// defines, a rule that sends traffic to a group that does not exist or uses a rule list that
// is not there. When p has no proxies to check the groups and rules with, src is only read,
// and model.ErrNoProxies is what is left, as with xray.
//
// A group of a type the core does not know (relay, url_test, a fork's smart) is refused
// here, on saving, and not with each profile: a template saved before keeps being served,
// and the app's core tells of the group itself. So is a chain Citrus refuses on loading
// (checkChains).
func CheckTemplate(p profile.Profile, src string) error {
	cfg, err := parseProfileTemplate(src)
	if err != nil {
		return err
	}
	if err := checkGroupTypes(cfg); err != nil {
		return err
	}
	if err := checkChainKeys(cfg); err != nil {
		return err
	}
	filled, _, err := filledConfig(cfg, p)
	if err != nil {
		return err
	}
	return checkChains(filled)
}

// checkGroupTypes refuses a group of a type the core does not know. A group that is not
// one, or has no name, is left to checkFilled.
func checkGroupTypes(cfg map[string]any) error {
	groups, _ := cfg["proxy-groups"].([]any)
	for _, x := range groups {
		if m, ok := x.(map[string]any); ok && str(m["name"]) != "" && !model.GroupType(str(m["type"])).Known() {
			return templateErr("template_group_type", str(m["name"]))
		}
	}
	return nil
}

// checkFilled checks a template with the user's proxies in it: on saving, against a user
// given every inbound; on every profile, against the user it is for.
func checkFilled(cfg map[string]any, p profile.Profile) error {
	known := map[string]bool{}
	for _, x := range policies {
		known[x] = true
	}
	if err := checkProxyNames(cfg, known); err != nil {
		return err
	}
	if err := checkGroups(cfg, known); err != nil {
		return err
	}
	return checkRules(cfg, p, known)
}

// checkProxyNames checks that every proxy has a name no policy or proxy before it has, and
// adds the names to known.
func checkProxyNames(cfg map[string]any, known map[string]bool) error {
	proxies, _ := cfg["proxies"].([]any)
	for i, x := range proxies {
		m, _ := x.(map[string]any)
		name := str(m["name"])
		switch {
		case name == "":
			return templateErr("template_proxy_name", strconv.Itoa(i+1))
		case known[name]:
			return templateErr("template_group_dup", name)
		}
		known[name] = true
	}
	return nil
}

// checkGroups checks that every group has a name nothing before it has, added to known, and
// that every member of a group is a known name.
func checkGroups(cfg map[string]any, known map[string]bool) error {
	rawGroups, ok := cfg["proxy-groups"].([]any)
	if !ok && cfg["proxy-groups"] != nil {
		return templateErr("template_groups", "")
	}
	var groups []map[string]any
	for i, x := range rawGroups {
		m, ok := x.(map[string]any)
		if !ok || str(m["name"]) == "" {
			return templateErr("template_group_name", strconv.Itoa(i+1))
		}
		if known[str(m["name"])] {
			return templateErr("template_group_dup", str(m["name"]))
		}
		known[str(m["name"])] = true
		groups = append(groups, m)
	}
	for _, g := range groups {
		members, _ := g["proxies"].([]any)
		for _, x := range members {
			if !known[str(x)] {
				return templateErr("template_group_member", str(g["name"])+" → "+str(x))
			}
		}
	}
	return nil
}

// checkRules checks the template's own rules, those after the panel's (directRules): each
// leads to a known name or to a sub-rule there is, and reads a list the template has.
func checkRules(cfg map[string]any, p profile.Profile, known map[string]bool) error {
	providers, _ := cfg["rule-providers"].(map[string]any)
	subRules, _ := cfg["sub-rules"].(map[string]any)
	rules, _ := cfg["rules"].([]any)
	for i, x := range rules[len(directRules(p.Direct)):] {
		r := str(x)
		typ, target, set := routing.RuleParts(r)
		switch {
		case typ == "":
			return templateErr("template_rule", strconv.Itoa(i+1))
		case typ == "SUB-RULE":
			if _, ok := subRules[target]; !ok {
				return templateErr("template_rule_target", strconv.Itoa(i+1)+" ("+target+")")
			}
		case !known[target]:
			return templateErr("template_rule_target", strconv.Itoa(i+1)+" ("+target+")")
		}
		if set != "" {
			if _, ok := providers[set]; !ok {
				return templateErr("template_rule_set", strconv.Itoa(i+1)+" ("+set+")")
			}
		}
	}
	return nil
}

// Starter is the template of the profile Render makes for p with g and m: the start of an
// admin's own. The proxies go, and the groups ask for them: every proxy of the user
// (include-all-proxies), those of some nodes (mikan: nodes), or of a section, its group's
// (mikan: sections).
func Starter(p profile.Profile, g model.GroupNames, m routing.Mode) ([]byte, error) {
	cfg, gs, err := renderConfig(p, g.WithDefaults(p.Lang), m)
	if err != nil {
		return nil, err
	}
	delete(cfg, "proxies")
	s := starter{p: p, main: gs.Main, byName: map[string]model.Proxy{}, perNode: map[int64]int{}, sections: sectionAsks(gs.Sections, p.Sections)}
	for _, x := range p.Proxies {
		s.byName[x.Name] = x
		s.perNode[x.Node]++
	}
	groups, _ := cfg["proxy-groups"].([]map[string]any)
	for _, grp := range groups {
		s.ask(grp)
	}
	// The panel adds the rules for its own hosts to every profile.
	if rules, ok := cfg["rules"].([]string); ok {
		cfg["rules"] = rules[len(directRules(p.Direct)):]
	}
	return marshalYAML(cfg)
}

// starter is what Starter makes the groups of p's profile ask for its proxies with.
type starter struct {
	p       profile.Profile
	main    string // the main group's name
	byName  map[string]model.Proxy
	perNode map[int64]int // the proxies of each node
	// sections are the asks of the groups of the sections, by the groups' names.
	sections map[string]map[string]any
}

// ask makes the group grp of the profile ask for the proxies it lists: a section's group for
// the section's, the main group of a profile of sections for the proxies of none, a group of
// every proxy for all, a group of every proxy of some nodes for the nodes'. A group of only
// some proxies of a node keeps them listed.
func (s starter) ask(grp map[string]any) {
	name := str(grp["name"])
	if ask, ok := s.sections[name]; ok {
		delete(grp, "proxies")
		grp["mikan"] = ask
		return
	}
	others, nodes, count := s.split(grp)
	whole := true // every proxy of the nodes it has some of
	for id, n := range nodes {
		whole = whole && n == s.perNode[id]
	}
	switch {
	case name == s.main && len(s.sections) > 0:
		// The servers of no section, wherever they are: listed they would tie the template to
		// this user's. They go after the sections' groups here, as the panel puts the proxies a
		// group asks for after the members it lists.
		grp["proxies"], grp["mikan"] = others, map[string]any{"sections": []any{noSection}}
	case count == 0:
		return
	case count == len(s.p.Proxies):
		grp["proxies"], grp["include-all-proxies"] = others, true
	case whole:
		var refs []any
		for _, n := range s.p.Nodes {
			if nodes[n.ID] > 0 {
				refs = append(refs, s.nodeRef(n.ID))
			}
		}
		grp["proxies"], grp["mikan"] = others, map[string]any{"nodes": refs}
	}
	if len(others) == 0 {
		if _, asks := grp["proxies"].([]string); asks && (grp["include-all-proxies"] == true || grp["mikan"] != nil) {
			delete(grp, "proxies")
		}
	}
}

// split are the members of grp that are no proxy of the profile, and of its proxies the count
// and how many each node has.
func (s starter) split(grp map[string]any) (others []string, nodes map[int64]int, count int) {
	members, _ := grp["proxies"].([]string)
	nodes = map[int64]int{}
	for _, m := range members {
		if x, ok := s.byName[m]; ok {
			nodes[x.Node]++
			count++
		} else {
			others = append(others, m)
		}
	}
	return others, nodes, count
}

// nodeRef is how a group asks for the proxies of the node id: by its name, or by its id when
// it has none or another node has the same.
func (s starter) nodeRef(id int64) any {
	for _, n := range s.p.Nodes {
		if n.ID == id && n.Name != "" {
			dup := slices.IndexFunc(s.p.Nodes, func(o model.Node) bool { return o.ID != id && o.Name == n.Name }) >= 0
			if !dup {
				return n.Name
			}
		}
	}
	return id
}

// noSection asks for the servers of no section (model.Ask).
const noSection = 0

// sectionAsks are the asks of the groups of the sections gs, by the groups' names: the servers
// of the section by its name, or by its id when the name reads as no section, or another of
// all has that name or an id that reads as it.
func sectionAsks(gs []routing.SectionGroup, all []model.Section) map[string]map[string]any {
	out := make(map[string]map[string]any, len(gs))
	for _, x := range gs {
		var ref any = x.Section.Name
		taken := x.Section.Name == strconv.Itoa(noSection)
		for _, o := range all {
			taken = taken || o.ID != x.Section.ID && (o.Name == x.Section.Name || strconv.FormatInt(o.ID, 10) == x.Section.Name)
		}
		if taken {
			ref = x.Section.ID
		}
		out[x.Group] = map[string]any{"sections": []any{ref}}
	}
	return out
}
