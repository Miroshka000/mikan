package nodesync

import (
	"slices"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// audience resolves the clients a rule names (users, folders, tariffs, server groups) to the
// names of their slots, using the same users and devices as the node state's policies: the
// egress filters' scoped rules and the server's routing name clients alike, and a node knows
// slots alone.
type audience struct {
	slots   map[int64][]string // user → its slots: its own and its devices'
	folders map[int64][]int64  // folder → its users
	tariffs map[int64][]int64
	groups  map[int64][]int64 // server group → its users
}

func newAudience(users []db.User, owners []db.ListSlotUsersRow, servers domain.ServerBook) *audience {
	a := &audience{slots: make(map[int64][]string, len(users)), folders: map[int64][]int64{}, tariffs: map[int64][]int64{}, groups: map[int64][]int64{}}
	for _, o := range owners {
		a.slots[o.UserID] = append(a.slots[o.UserID], o.SlotName)
	}
	for _, u := range users {
		if u.FolderID.Valid {
			a.folders[u.FolderID.Int64] = append(a.folders[u.FolderID.Int64], u.ID)
		}
		if g := servers.GroupOf(u); g != 0 {
			a.groups[g] = append(a.groups[g], u.ID)
		}
		if u.TariffID.Valid {
			a.tariffs[u.TariffID.Int64] = append(a.tariffs[u.TariffID.Int64], u.ID)
		}
	}
	return a
}

// slotsOf are the slots of the users named and of the users in the folders, tariffs and server
// groups named, sorted.
func (a *audience) slotsOf(users, folders, tariffs, groups []int64) []string {
	selected := map[int64]bool{}
	for _, id := range users {
		selected[id] = true
	}
	for _, by := range []struct {
		ids     []int64
		members map[int64][]int64
	}{{folders, a.folders}, {tariffs, a.tariffs}, {groups, a.groups}} {
		for _, id := range by.ids {
			for _, u := range by.members[id] {
				selected[u] = true
			}
		}
	}
	var out []string
	for id := range selected {
		out = append(out, a.slots[id]...)
	}
	slices.Sort(out)
	return out
}
