package api

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// listOracle is the users list as it was worked out in Go before its filter went to
// PostgreSQL (P-05): every user read with every grant, group and field, each part of the
// filter applied to each user in turn. It stays as the oracle the SQL list is held to
// (TestUserListMatchesTheOracle); the code is the old one, renamed.
type listOracle struct {
	users  []db.User // newest first, as ListUsers reads them
	grants domain.GrantsLeft
	// fields are the values of the users' own fields, lowercased (searchText).
	fields                map[int64][]string
	members, tariffGroups map[int64]int64
	folders, groups       []int64
	now                   time.Time
}

func loadListOracle(t *testing.T, ctx context.Context, q *db.Queries, now time.Time) listOracle {
	t.Helper()
	o := listOracle{now: now}
	var err error
	if o.users, err = q.ListUsers(ctx); err != nil {
		t.Fatal(err)
	}
	if o.grants, err = domain.LoadGrantsLeft(ctx, q, now); err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(o.users))
	for i, u := range o.users {
		ids[i] = u.ID
	}
	all, err := userFields(ctx, q, ids, everyFieldClass)
	if err != nil {
		t.Fatal(err)
	}
	o.fields = searchText(all)
	if o.members, err = domain.UserGroupIDs(ctx, q); err != nil {
		t.Fatal(err)
	}
	if o.tariffGroups, err = domain.TariffGroupIDs(ctx, q); err != nil {
		t.Fatal(err)
	}
	folders, err := q.ListFolders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range folders {
		o.folders = append(o.folders, f.ID)
	}
	groups, err := q.ListGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		o.groups = append(o.groups, g.ID)
	}
	return o
}

// searchText is the users' values, lowercased, by user: what the list's search looks
// through besides the name, contact, note and tags. Each value is matched on its own, so the
// answer does not depend on the order a map gives them in.
func searchText(fields map[int64]map[string]string) map[int64][]string {
	out := make(map[int64][]string, len(fields))
	for id, kv := range fields {
		for _, v := range kv {
			out[id] = append(out[id], strings.ToLower(v))
		}
	}
	return out
}

func oracleFolderMatches(f folderFilter, u db.User) bool { return f.any || f.id == u.FolderID }

// oracleFolderKey is the key of a user's folder in folder_counts.
func oracleFolderKey(u db.User) string {
	if !u.FolderID.Valid {
		return "none"
	}
	return strconv.FormatInt(u.FolderID.Int64, 10)
}

// oracleHiddenMatches: "hide" lists the users that are not hidden, "show" all, "only" the hidden.
func oracleHiddenMatches(mode string, u db.User) bool {
	switch mode {
	case "show":
		return true
	case "only":
		return u.Hidden != 0
	}
	return u.Hidden == 0
}

func oracleAttentionRank(state string) int {
	switch state {
	case domain.StateLimited:
		return 0
	case domain.StateExpiring:
		return 1
	case domain.StateExpired:
		return 2
	}
	return -1
}

// groupOf is the group u is in: its own, or its tariff's.
func (o listOracle) groupOf(u db.User) int64 {
	tariff := int64(0)
	if u.TariffID.Valid {
		tariff = o.tariffGroups[u.TariffID.Int64]
	}
	return domain.GroupOf(o.members[u.ID], tariff)
}

// groupKey is the key of the group u is in in group_counts.
func (o listOracle) groupKey(u db.User) string {
	if g := o.groupOf(u); g != 0 {
		return strconv.FormatInt(g, 10)
	}
	return "none"
}

// facets are the parts of f the list counts users by, each on its own.
func (o listOracle) facets(f userFilter, u db.User) (okHidden, okFolder, okGroup, okSource bool) {
	g := o.groupOf(u)
	okGroup = f.group.any || f.group.id == sql.NullInt64{Int64: g, Valid: g != 0}
	return oracleHiddenMatches(f.hidden, u), oracleFolderMatches(f.folder, u), okGroup, f.source == "all" || f.source == u.Source
}

// wants is the rest of f, for a user whose facets match and whose state is st: the state
// and the search.
func (o listOracle) wants(f userFilter, u db.User, st string) bool {
	if f.state == stateAttention {
		if oracleAttentionRank(st) < 0 {
			return false
		}
	} else if f.state != "all" && !(st == f.state || (f.state == domain.StateActive && st == domain.StateExpiring)) {
		return false
	}
	return f.query == "" || o.searched(f, u)
}

// searched: f's search finds u in what it looks through (userSearch).
func (o listOracle) searched(f userFilter, u db.User) bool {
	text := u.Tags
	switch {
	case f.search.adminFields:
		text = u.Name + " " + u.Contact + " " + u.Note + " " + u.Tags
	case f.search.name:
		text = u.Name + " " + u.Tags
	}
	return strings.Contains(strings.ToLower(text), f.query) ||
		f.search.adminFields && slices.ContainsFunc(o.fields[u.ID], func(v string) bool { return strings.Contains(v, f.query) })
}

func (o listOracle) state(u db.User) string { return domain.State(u, o.grants.Main(u.ID), o.now) }

// matching are the ids of the users f matches, in the list's order.
func (o listOracle) matching(f userFilter) []int64 {
	ids := []int64{}
	for _, u := range o.users {
		if okHidden, okFolder, okGroup, okSource := o.facets(f, u); okHidden && okFolder && okGroup && okSource && o.wants(f, u, o.state(u)) {
			ids = append(ids, u.ID)
		}
	}
	return ids
}

// list is what the list answered for f: the page's ids and states, and the body without its
// items, counted on every page as the old list did.
func (o listOracle) list(f userFilter, limit, offset int) (ids []int64, states []string, out listUsersOutput) {
	b := &out.Body
	b.FolderCounts = map[string]int{"none": 0}
	b.SourceCounts = map[string]int{}
	for _, s := range domain.UserOrigins {
		b.SourceCounts[s] = 0
	}
	for _, id := range o.folders {
		b.FolderCounts[strconv.FormatInt(id, 10)] = 0
	}
	b.GroupCounts = map[string]int{"none": 0}
	for _, id := range o.groups {
		b.GroupCounts[strconv.FormatInt(id, 10)] = 0
	}
	var matched []db.User
	for _, u := range o.users {
		b.UsersTotal++
		if u.Hidden != 0 {
			b.HiddenTotal++
		}
		okHidden, okFolder, okGroup, okSource := o.facets(f, u)
		if okHidden && okGroup && okSource {
			b.FolderCounts[oracleFolderKey(u)]++
		}
		if okHidden && okFolder && okSource {
			b.GroupCounts[o.groupKey(u)]++
		}
		if okHidden && okFolder && okGroup {
			b.SourceCounts[u.Source]++
		}
		if !okHidden || !okFolder || !okGroup || !okSource {
			continue
		}
		st := o.state(u)
		c := &b.Counts
		c.All++
		switch st {
		case domain.StateActive:
			c.Active++
		case domain.StateExpiring:
			c.Expiring++
			c.Active++
		case domain.StateLimited:
			c.Limited++
		case domain.StateExpired:
			c.Expired++
		case domain.StateDisabled:
			c.Disabled++
		}
		if o.wants(f, u, st) {
			matched = append(matched, u)
		}
	}
	if f.state == stateAttention {
		slices.SortStableFunc(matched, func(a, b db.User) int {
			return oracleAttentionRank(o.state(a)) - oracleAttentionRank(o.state(b))
		})
	}
	b.Total = len(matched)
	for _, u := range matched[min(offset, len(matched)):min(offset+limit, len(matched))] {
		ids, states = append(ids, u.ID), append(states, o.state(u))
	}
	return ids, states, out
}
