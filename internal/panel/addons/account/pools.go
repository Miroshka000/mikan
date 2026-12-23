package account

import (
	"context"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// AccountPool is a server group a subscription has with a limit of its own.
type AccountPool struct {
	Name      string `json:"name"`
	Used      int64  `json:"used"`
	Limit     int64  `json:"limit"`
	Packages  int64  `json:"packages" doc:"Остаток пакетов этой группы"`
	Exhausted bool   `json:"exhausted" doc:"Трафик группы кончился"`
}

// Pools are the server groups each of users has with a limit of its own, by the subscription. As on
// the subscription's page, a group none of whose servers the subscription may use says nothing, nor
// does one that counts to the main traffic, has no limit or is closed. Each table is read once,
// however many users.
func Pools(ctx context.Context, q *db.Queries, users []db.User, now time.Time) (map[int64][]AccountPool, error) {
	ids := idsOf(users)
	rows, err := q.ListAccountPools(ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	servers, err := domain.LoadServerBookOf(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	ins, err := q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	names, err := domain.PoolNames(ctx, q)
	if err != nil {
		return nil, err
	}
	grants, err := domain.GrantsLeftOf(ctx, q, ids, now)
	if err != nil {
		return nil, err
	}
	reach := make(map[int64]map[int64]bool, len(users))
	for _, u := range users {
		reach[u.ID] = domain.AccessOf(u, servers.Of(u)).Groups(ins)
	}
	out := map[int64][]AccountPool{}
	for _, r := range rows {
		if !reach[r.UserID][r.PoolID] {
			continue
		}
		left := grants.Pool(r.UserID, r.PoolID)
		out[r.UserID] = append(out[r.UserID], AccountPool{Name: names[r.PoolID], Used: r.UsedUp + r.UsedDown, Limit: r.TrafficLimit.Int64,
			Packages: left, Exhausted: domain.PoolExhausted(r, left)})
	}
	return out, nil
}
