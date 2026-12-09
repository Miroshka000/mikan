package subsrc

import (
	"context"

	"mikan/internal/panel/store/db"
	"mikan/internal/sub/build"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/serve"
)

// Sections of servers (#347): the config holds them in the admin's order, a host its own
// (Inbound); the profiles put the servers under them, the page shows them in blocks.

// loadSections are the sections of servers in their order.
func loadSections(ctx context.Context, q *db.Queries) ([]submodel.Section, error) {
	rows, err := q.ListServerSections(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]submodel.Section, len(rows))
	for i, r := range rows {
		out[i] = submodel.Section{ID: r.ID, Name: r.Name, Prefix: r.Prefix}
	}
	return out, nil
}

// SectionInfo is a block of the servers the subscription page shows: a section's heading and
// the subscriber's servers in it, named as in the Clash profile (without the prefix) and in
// its order. The block of the servers in no section has no heading ("").
type SectionInfo struct {
	Name    string   `json:"name"`
	Servers []string `json:"servers"`
}

// infoSections are the blocks of the servers of sub, whose inbounds are ins (Inbounds'), for
// user; devices is the count of its bound devices for {devices} in a name, -1 without binding.
// nil when none of its servers is in a section: the page lists the locations then.
func (h *Handler) infoSections(sub *subscription, user serve.User, ins []submodel.Inbound, devices int64) []SectionInfo {
	cfg := sub.cfg
	if len(cfg.Sections) == 0 {
		return nil
	}
	sectionOf := map[int64]int64{}
	for _, in := range ins {
		for _, host := range in.Hosts {
			if host.Section != 0 && !host.Hidden {
				sectionOf[host.ID] = host.Section
			}
		}
	}
	if len(sectionOf) == 0 {
		return nil
	}
	// The names as the profile gives them to this subscriber: its values in them, its pick of
	// a host's more addresses, a repeated name numbered. The keys play no part in a name.
	ps := build.Proxies(build.Profile{Keys: previewKeys, Inbounds: ins, Nodes: cfg.Nodes, Fingerprint: cfg.Fingerprint, Fragment: cfg.Fragment,
		Vars: serve.Values(user, devices, cfg.Config, h.now()), Seed: sub.u.SubToken, Groups: cfg.Groups.WithDefaults(cfg.Lang)})
	return sectionBlocks(ps, sectionOf, cfg.Sections)
}

// sectionBlocks are the servers ps, in the profile's order, in blocks by the sections of their
// hosts (sectionOf, by host id): the ones in no section first, then each section of sections
// that has some, in that order. A section sections does not have is none, as the profiles
// take it. nil when no server is in a section.
func sectionBlocks(ps []submodel.Proxy, sectionOf map[int64]int64, sections []submodel.Section) []SectionInfo {
	rank := make(map[int64]int, len(sections))
	for i, s := range sections {
		rank[s.ID] = i + 1
	}
	blocks := make([][]string, len(sections)+1)
	for _, p := range ps {
		r := rank[sectionOf[p.Host]]
		blocks[r] = append(blocks[r], p.Name)
	}
	if len(blocks[0]) == len(ps) {
		return nil
	}
	var out []SectionInfo
	if len(blocks[0]) > 0 {
		out = append(out, SectionInfo{Name: "", Servers: blocks[0]})
	}
	for i, s := range sections {
		if servers := blocks[i+1]; len(servers) > 0 {
			out = append(out, SectionInfo{Name: s.Name, Servers: servers})
		}
	}
	return out
}
