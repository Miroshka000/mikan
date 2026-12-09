package routing

import (
	"strings"

	"mikan/internal/sub/model"
)

// SectionGroup is the group of a section of servers (#347) in the built-in profile.
type SectionGroup struct {
	Section model.Section
	// Group is the group's name: the section's, or the first free one with a number after it
	// when a proxy or a group before it has that name (free).
	Group string
}

// NoteSectionRenamed is the code of a preview's note on a section whose name a proxy or
// another group has: its group takes the name with a number after it.
const NoteSectionRenamed = "section_renamed"

// sectionGroups add a group of each of sections the client has servers of, in their order: a
// select of its servers in their order, named after the section, or by a free name when a
// proxy or a group has that one (taken, in lower case, takes the names given). A section of no
// valid name has none. rest are the names of the servers of ps in no section's group, which
// the main group takes itself.
func (gs *Groups) sectionGroups(ps []model.Proxy, sections []model.Section, taken map[string]bool) (groups []model.Group, rest []string) {
	grouped := map[int64]bool{}
	for _, s := range sections {
		grouped[s.ID] = s.ID != 0 && model.ValidName(s.Name) == nil
	}
	members := map[int64][]string{}
	for _, x := range ps {
		if grouped[x.Section] {
			members[x.Section] = append(members[x.Section], x.Name)
		} else {
			rest = append(rest, x.Name)
		}
	}
	for _, s := range sections {
		own := members[s.ID]
		if len(own) == 0 {
			continue
		}
		delete(members, s.ID) // a section listed twice has one group
		name := free(s.Name, taken)
		taken[strings.ToLower(name)] = true
		groups = append(groups, model.Group{Name: name, Type: model.Select, Members: own})
		gs.Sections = append(gs.Sections, SectionGroup{Section: s, Group: name})
	}
	return groups, rest
}

// SectionGroups are the groups of the sections BuildGroups makes over ps with g and s: the
// groups of the routes and of the own rules come after them and do not change them.
func SectionGroups(ps []model.Proxy, nodes []model.Node, sections []model.Section, g model.GroupNames, s Servers) []SectionGroup {
	if len(sections) == 0 {
		return nil
	}
	return BuildGroups(ps, nodes, sections, g, s, Balance{}, nil, nil, "").Sections
}

// SectionNotes are the preview's notes of core on the sections whose group is named otherwise
// than they are (SectionGroup.Group), each by the section's name.
func (gs Groups) SectionNotes(core string) []model.Note {
	var out []model.Note
	for _, s := range gs.Sections {
		if s.Group != s.Section.Name {
			out = append(out, model.Note{Core: core, Subject: s.Section.Name, Code: NoteSectionRenamed})
		}
	}
	return out
}
