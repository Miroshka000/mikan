package serve

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"

	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
)

// The sections of servers (#347) as mikan's own apps show them: the app asks with "sections"
// in X-Mikan-Features (apps.FeaturesHeader), and the answer with a profile carries
// X-Mikan-Sections when a server of the profile is in a section. The profile is the same for
// every app: the sections are groups of it in Clash and sing-box, and prefixes of the names in
// the links and the Xray JSON.
const (
	// SectionsHeader is "base64:" and the JSON of AppSections.
	SectionsHeader = "X-Mikan-Sections"

	featureSections = "sections"
	// appSectionsMax is the most X-Mikan-Sections takes: the reverse proxies that bound
	// X-Mikan-Groups (appGroupsMax) stand in front of it too.
	appSectionsMax = appGroupsMax
)

// AppSections is the JSON of X-Mikan-Sections. V changes only when an app that reads version 1
// would read the new one wrong; fields are only ever added.
type AppSections struct {
	V int `json:"v"`
	// Main is the profile's main group, which the groups of the sections are in; null in a
	// format without groups (the links, the Xray JSON) and in a profile of an own template.
	Main *string `json:"main"`
	// Sections are the sections the profile has servers of, in the admin's order.
	Sections []AppSection `json:"sections"`
}

// AppSection is one section of the profile.
type AppSection struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Group is the name of the section's group in the profile, which may differ from Name when
	// a server or another group has that; null where the profile has none.
	Group *string `json:"group"`
	// Proxies are the names of the section's servers in the profile, with the section's prefix
	// in the formats without groups; null when the names did not fit in the header.
	Proxies []string `json:"proxies"`
}

// sectionGroups are the groups of the sections in a profile of the built-in groups: the main
// group and the group of each section by its id. The zero value is a profile without them.
type sectionGroups struct {
	main   string
	groups map[int64]string
}

// builtinSections are the groups of prof's sections in its built-in profile of groups (Clash,
// sing-box), for X-Mikan-Sections; none when the app does not ask for them. They are what the
// renderers make of the same profile (routing.SectionGroups).
func (f *profileFetch) builtinSections(prof profile.Profile) sectionGroups {
	if !f.sections || len(prof.Sections) == 0 {
		return sectionGroups{}
	}
	g := f.cfg.Groups.WithDefaults(f.cfg.Lang)
	out := sectionGroups{main: g.Main, groups: map[int64]string{}}
	for _, s := range routing.SectionGroups(prof.Proxies, prof.Nodes, prof.Sections, g, prof.Routes.Servers) {
		out.groups[s.Section.ID] = s.Group
	}
	return out
}

// appSections are the sections of sections the servers ps of a profile are in, in their order,
// with the profile's groups of them g.
func appSections(sections []model.Section, ps []model.Proxy, g sectionGroups) AppSections {
	names := map[int64][]string{}
	for _, x := range ps {
		if x.Section != 0 {
			names[x.Section] = append(names[x.Section], x.Name)
		}
	}
	out := AppSections{V: 1}
	if g.main != "" {
		out.Main = &g.main
	}
	for _, s := range sections {
		if len(names[s.ID]) == 0 {
			continue
		}
		x := AppSection{ID: s.ID, Name: s.Name, Proxies: names[s.ID]}
		if group, ok := g.groups[s.ID]; ok {
			x.Group = &group
		}
		out.Sections = append(out.Sections, x)
		delete(names, s.ID) // a section listed twice is told once
	}
	return out
}

// header is the X-Mikan-Sections value of s; "" without sections. Past appSectionsMax the
// server names go, then the last sections, should many still not fit; none at all fits: "".
func (s AppSections) header() string {
	if len(s.Sections) == 0 {
		return ""
	}
	encode := func() string {
		b, _ := json.Marshal(s)
		return "base64:" + base64.StdEncoding.EncodeToString(b)
	}
	v := encode()
	if len(v) <= appSectionsMax {
		return v
	}
	s.Sections = slices.Clone(s.Sections)
	for i := range s.Sections {
		s.Sections[i].Proxies = nil
	}
	for v = encode(); len(v) > appSectionsMax && len(s.Sections) > 0; v = encode() {
		s.Sections = s.Sections[:len(s.Sections)-1]
	}
	if len(s.Sections) == 0 {
		return ""
	}
	return v
}

// sectionsHeaders put X-Mikan-Sections, the sections s of the profile, on the answer to a
// Mikan app; nothing without sections.
func sectionsHeaders(hd http.Header, s AppSections) {
	if v := s.header(); v != "" {
		hd.Set(SectionsHeader, v)
	}
}
