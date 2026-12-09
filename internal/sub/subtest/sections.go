package subtest

import (
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
)

// Section ids of Sectioned: listed in another order than their ids'.
const (
	SectionFast    int64 = 5 // «Быстрые», listed first
	SectionReserve int64 = 3 // «Резерв»
	SectionEmpty   int64 = 7 // «Пустой», of an inbound the user is not given
)

// Sectioned is the user of Multi with servers in sections (#347): the VLESS Vision of the
// Netherlands and the renamed one of the US in «Быстрые», the Hysteria2 of the Netherlands and
// the TUIC of the US in «Резерв», and «Пустой» of the inbound of the node Multi does not give.
// Each of those servers is reached at a host of its own (InSection); the others are in none.
func Sectioned() User {
	u := Multi()
	u.Build.Sections = []model.Section{
		{ID: SectionFast, Name: "Быстрые", Prefix: "⚡ "},
		{ID: SectionReserve, Name: "Резерв", Prefix: "Резерв · "},
		{ID: SectionEmpty, Name: "Пустой", Prefix: "∅ "},
	}
	InSection(u.Build.Inbounds, map[int64]int64{4: SectionFast, 100: SectionFast, 2: SectionReserve, 102: SectionReserve, 200: SectionEmpty})
	return u
}

// InSection puts the inbounds of ins with an id of sections in the section it names: their
// default host is one of the panel's (its id ten times the inbound's) in that section.
func InSection(ins []model.Inbound, sections map[int64]int64) {
	for i, in := range ins {
		if s, ok := sections[in.ID]; ok {
			ins[i].Hosts = []model.Host{{ID: in.ID * 10, Section: s}}
		}
	}
}

// SectionVariants are the users of the golden files of sections: Sectioned with the admin's
// settings, in an app of a current core.
var SectionVariants = []Variant{
	{"multi-sections", Sectioned, true, apps.App{Family: apps.FamilyMihomo, Core: apps.Version{1, 19, 32}}, model.GroupNames{}},
}
