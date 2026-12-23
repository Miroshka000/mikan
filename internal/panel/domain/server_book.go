package domain

import (
	"context"
	"database/sql"

	"mikan/internal/panel/store/db"
)

// ServerBook is what every client stands on, read at once (LoadServerBook): the servers of
// every tariff and every group that chose them, and the group of every client and tariff that
// has one. The nodes and the block detector tell every client's access from it, as UserServers
// tells one client's.
type ServerBook struct {
	tariffs     map[int64]Servers // the tariffs that chose servers (AllTariffServers)
	groups      map[int64]Servers // the groups that chose servers
	members     map[int64]int64   // the group of each client that has one of its own
	tariffGroup map[int64]int64   // the group of each tariff that has one
}

// LoadServerBook reads the book from q.
func LoadServerBook(ctx context.Context, q *db.Queries) (ServerBook, error) {
	return loadServerBook(ctx, q, func() (map[int64]int64, error) { return UserGroupIDs(ctx, q) })
}

// LoadServerBookOf is the book for the clients ids alone: it tells of no other client, and does not
// read the groups of all of them for a few.
func LoadServerBookOf(ctx context.Context, q *db.Queries, ids []int64) (ServerBook, error) {
	return loadServerBook(ctx, q, func() (map[int64]int64, error) {
		rows, err := q.ListUserGroupIDsOf(ctx, ids)
		out := make(map[int64]int64, len(rows))
		for _, r := range rows {
			out[r.UserID] = r.GroupID
		}
		return out, err
	})
}

// loadServerBook reads the book from q with the groups members gives of the clients.
func loadServerBook(ctx context.Context, q *db.Queries, members func() (map[int64]int64, error)) (ServerBook, error) {
	var b ServerBook
	var err error
	if b.tariffs, err = AllTariffServers(ctx, q); err != nil {
		return b, err
	}
	if b.groups, err = groupChoices(ctx, q); err != nil {
		return b, err
	}
	if b.members, err = members(); err != nil {
		return b, err
	}
	b.tariffGroup, err = TariffGroupIDs(ctx, q)
	return b, err
}

// groupChoices are the servers of the groups that have a choice of their own, by the group.
func groupChoices(ctx context.Context, q *db.Queries) (map[int64]Servers, error) {
	groups, err := q.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	chosen := map[int64]Servers{}
	for _, g := range groups {
		if g.ChosenServers != 0 {
			chosen[g.ID] = Servers{Nodes: map[int64]bool{}, Inbounds: map[int64]bool{}}
		}
	}
	if len(chosen) == 0 {
		return chosen, nil
	}
	nodes, err := q.ListAllGroupNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if s, ok := chosen[n.GroupID]; ok {
			s.Nodes[n.NodeID] = true
		}
	}
	inbounds, err := q.ListAllGroupInbounds(ctx)
	if err != nil {
		return nil, err
	}
	for _, in := range inbounds {
		if s, ok := chosen[in.GroupID]; ok {
			s.Inbounds[in.InboundID] = true
		}
	}
	return chosen, nil
}

// UserGroupIDs is the group of every client that has one of its own, by the client's id.
func UserGroupIDs(ctx context.Context, q *db.Queries) (map[int64]int64, error) {
	rows, err := q.ListUserGroupIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.UserID] = r.GroupID
	}
	return out, nil
}

// TariffGroupIDs is the group of every tariff that has one, by the tariff's id.
func TariffGroupIDs(ctx context.Context, q *db.Queries) (map[int64]int64, error) {
	rows, err := q.ListTariffGroupIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.TariffID] = r.GroupID
	}
	return out, nil
}

// GroupOf is the group u is in (GroupOf).
func (b ServerBook) GroupOf(u db.User) int64 {
	tariff := int64(0)
	if u.TariffID.Valid {
		tariff = b.tariffGroup[u.TariffID.Int64]
	}
	return GroupOf(b.members[u.ID], tariff)
}

// Of are the servers u stands on: its group's when the group chose them, else its tariff's.
func (b ServerBook) Of(u db.User) Servers {
	if s, ok := b.groups[b.GroupOf(u)]; ok {
		return s
	}
	return ServersOf(b.tariffs, u.TariffID)
}

// OfTariff are the servers a client of tariff id stands on without a group of its own
// (TariffClientServers).
func (b ServerBook) OfTariff(id int64) Servers {
	if s, ok := b.groups[b.tariffGroup[id]]; ok {
		return s
	}
	return ServersOf(b.tariffs, sql.NullInt64{Int64: id, Valid: true})
}
