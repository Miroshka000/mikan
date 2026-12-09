package build

import (
	"slices"
	"strconv"

	"mikan/internal/sub/model"
)

// Prefixed are ps with the prefixes of their sections (model.Section.Prefix) in front of their
// names, for the formats that have no groups to show the sections by: share links and the Xray
// JSON (#347). A prefixed name is one line of at most NameMax letters without the spaces around
// it, and unique among the servers: the names of the servers without a prefix stay theirs, and
// a prefixed one that would take one of them, or another's, gets a number after it, as Proxies
// numbers them. ps come back as they are when none of their sections has a prefix.
func Prefixed(ps []model.Proxy, sections []model.Section) []model.Proxy {
	prefix := make(map[int64]string, len(sections))
	for _, s := range sections {
		if _, seen := prefix[s.ID]; !seen {
			prefix[s.ID] = s.Prefix
		}
	}
	if !slices.ContainsFunc(ps, func(x model.Proxy) bool { return prefix[x.Section] != "" }) {
		return ps
	}
	used := make(map[string]bool, len(ps))
	for _, x := range ps {
		if prefix[x.Section] == "" {
			used[x.Name] = true
		}
	}
	out := slices.Clone(ps)
	for i, x := range out {
		p := prefix[x.Section]
		if p == "" {
			continue
		}
		own := withinNameMax(shownName(p + x.Name))
		if own == "" {
			own = x.Name
		}
		name := own
		for n := 2; used[name]; n++ {
			name = own + " " + strconv.Itoa(n)
		}
		used[name] = true
		out[i].Name = name
	}
	return out
}
