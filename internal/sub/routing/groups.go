package routing

import (
	"slices"
	"strings"

	"mikan/internal/sub/model"
	"mikan/internal/textutil"
)

// Groups are the groups of the built-in profile, and the group each route's target goes to.
type Groups struct {
	List       []model.Group
	Main, Auto string
	// route is the group of servers of each route BuildGroups was given; "": none, the route
	// goes to the main group.
	route []string
	// pinned is the group of each target of servers of the own rules (pins.go).
	pinned map[Target]string
	// Pins are the groups of the targets of servers, of the routes and of the own rules, by
	// name: the target each is of. A core that cannot carry a group's servers tells of it.
	Pins map[string]Target
	// Empty are the targets of servers the client has no server of, in the order they came:
	// what goes to them goes to the main group, and the preview tells of them.
	Empty []Target
	// Sections are the groups of the sections of servers, in their order (sections.go).
	Sections []SectionGroup
}

// BuildGroups are the groups of the built-in profile over ps: the main group, where the user
// picks the automatic choice, a country, a server of no section or a section; the automatic
// choice (b) of the servers not kept out of it (autoMembers); with several nodes a group per
// country, the fastest of its servers, unless s.NoCountries; a group per section of sections
// the client has servers of (sections.go); a group per route sent to servers of ps (routes are
// those of the intent the app takes, in order); a group per target of servers of the own rules
// (pins.go); and PROXY, the main group by the name Clash apps assume for it. A route's group
// whose name another has already is left out, and the route goes to the main group then: the
// profile must load whatever the admin typed. So does a target of servers ps has none of. A
// section's group gives way to the groups of the routes and the own rules, whose names the
// apps keep the servers picked in by: it takes a free name.
func BuildGroups(ps []model.Proxy, nodes []model.Node, sections []model.Section, g model.GroupNames, s Servers, b Balance, routes []Route, own []Rule, lang string) Groups {
	names := make([]string, len(ps))
	for i, x := range ps {
		names[i] = x.Name
	}
	var countries []model.Group
	if !s.NoCountries {
		countries = countryGroups(nodes, ps, g, names, b)
	}
	auto := model.Group{Name: g.Auto, Type: b.Type, Members: autoMembers(ps, nodes, names), URL: b.URL, Interval: b.Interval}
	if b.Type == model.URLTest {
		auto.Tolerance = b.Tolerance
	}
	taken := map[string]bool{}
	for _, n := range append(append([]string{}, names...), g.Main, g.Auto, model.AliasGroup) {
		taken[strings.ToLower(n)] = true
	}
	main := []string{g.Auto}
	for _, c := range countries {
		taken[strings.ToLower(c.Name)] = true
		main = append(main, c.Name)
	}
	gs := Groups{Main: g.Main, Auto: g.Auto, route: make([]string, len(routes)), pinned: map[Target]string{}, Pins: map[string]Target{},
		List: append([]model.Group{{Name: g.Main, Type: model.Select}, auto}, countries...)}
	gs.routeGroups(ps, routes, taken, lang)
	gs.pinGroups(ps, nodes, own, taken, lang)
	sectioned, rest := gs.sectionGroups(ps, sections, taken)
	main = append(main, rest...)
	for _, x := range sectioned {
		main = append(main, x.Name)
	}
	gs.List[0].Members = main
	// The sections' groups come after the countries all the same, ahead of the routes'.
	gs.List = slices.Insert(gs.List, 2+len(countries), sectioned...)
	if g.Main != model.AliasGroup {
		gs.List = append(gs.List, model.Group{Name: model.AliasGroup, Type: model.Select, Members: []string{g.Main}, Hidden: true})
	}
	return gs
}

// routeGroups add a group per route to servers of ps, named after the route (Icon and Name,
// NameEN on a panel in English): its servers, and the main group to fall back on. taken are
// the names of groups and proxies so far, in lower case.
func (gs *Groups) routeGroups(ps []model.Proxy, routes []Route, taken map[string]bool, lang string) {
	for i, r := range routes {
		if !r.To.Servers() {
			continue
		}
		own := r.To.members(ps)
		if len(own) == 0 {
			gs.empty(r.To)
			continue
		}
		name := r.Icon + " " + r.Name
		if textutil.Lang(lang).En() {
			name = r.Icon + " " + r.NameEN
		}
		name = groupName(name)
		// A name already taken: the main group.
		if taken[strings.ToLower(name)] {
			continue
		}
		taken[strings.ToLower(name)] = true
		gs.List = append(gs.List, model.Group{Name: name, Type: model.Select, Members: append(own, gs.Main)})
		gs.route[i], gs.Pins[name] = name, r.To
	}
}

// empty tells of t, a target of servers the client has none of, once.
func (gs *Groups) empty(t Target) {
	if !slices.Contains(gs.Empty, t) {
		gs.Empty = append(gs.Empty, t)
	}
}

// NoteTargetEmpty is the code of a preview's note on a target of servers the client has none
// of: what goes to it goes to the main group.
const NoteTargetEmpty = "target_empty"

// EmptyNotes are the preview's notes of core on the targets of servers the client has none of
// (Empty), each by how the settings write it (Target.Ref).
func (gs Groups) EmptyNotes(core string) []model.Note {
	var out []model.Note
	for _, t := range gs.Empty {
		out = append(out, model.Note{Core: core, Subject: t.Ref(), Code: NoteTargetEmpty})
	}
	return out
}

// groupName is s fit to name a group: a rule is split on commas ("ChatGPT, Claude, Gemini" as
// a target breaks the profile), and a quote or a backslash is no name's (model.NameBadChars).
var groupName = strings.NewReplacer(", ", " · ", ",", " ", `"`, "", "'", "", `\`, "").Replace

// Of is the group that t, the target of route i of BuildGroups' (-1 for a rule of no route),
// goes to; "" for a policy (direct, reject, drop), which is no group. A target of servers
// with no group of its own (none of its servers, or a route's name taken) is the main group.
func (gs Groups) Of(t Target, route int) string {
	switch t.Kind {
	case ToMain:
		return gs.Main
	case ToAlias:
		return model.AliasGroup
	case ToAuto:
		return gs.Auto
	case ToNode, ToInbound, ToProto:
		if route >= 0 && route < len(gs.route) && gs.route[route] != "" {
			return gs.route[route]
		}
		if name := gs.pinned[t]; route < 0 && name != "" {
			return name
		}
		return gs.Main
	case ToGroup:
		return t.Group
	}
	return ""
}

// Resolve is t, the target of route i of BuildGroups' (-1 for a rule of no route), as the
// group it goes to (ToGroup); a policy (direct, reject, drop) stays as it is.
func (gs Groups) Resolve(t Target, route int) Target {
	if name := gs.Of(t, route); name != "" {
		return Target{Kind: ToGroup, Group: name}
	}
	return t
}

// autoMembers are the names of ps the automatic choice takes: those not kept out of it, by
// their inbound (model.Proxy.NoAuto) or their node (model.Node.NoAuto). An empty choice
// breaks the profile, so with every server kept out it takes all of them, as before.
func autoMembers(ps []model.Proxy, nodes []model.Node, names []string) []string {
	out := map[int64]bool{}
	for _, n := range nodes {
		if n.NoAuto {
			out[n.ID] = true
		}
	}
	var in []string
	for i, x := range ps {
		if !x.NoAuto && !out[x.Node] {
			in = append(in, names[i])
		}
	}
	if len(in) == 0 || len(in) == len(names) {
		return names
	}
	return in
}

// countryGroups pick the fastest proxy of each node when ps spans several nodes. A node
// whose name would clash with another group or a proxy gets no group.
func countryGroups(nodes []model.Node, ps []model.Proxy, g model.GroupNames, names []string, b Balance) []model.Group {
	if len(nodes) < 2 {
		return nil
	}
	taken := map[string]bool{strings.ToLower(g.Main): true, strings.ToLower(g.Auto): true, strings.ToLower(model.AliasGroup): true}
	for _, n := range names {
		taken[strings.ToLower(n)] = true
	}
	var out []model.Group
	present := 0
	for _, n := range nodes {
		var own []string
		for _, x := range ps {
			if x.Node == n.ID {
				own = append(own, x.Name)
			}
		}
		if len(own) == 0 {
			continue
		}
		present++
		key := strings.ToLower(n.Name)
		if model.ValidName(n.Name) != nil || taken[key] {
			continue
		}
		taken[key] = true
		out = append(out, model.Group{Name: n.Name, Type: model.URLTest, Members: own, URL: b.URL, Interval: b.Interval, Tolerance: b.Tolerance})
	}
	if present < 2 {
		return nil
	}
	return out
}
