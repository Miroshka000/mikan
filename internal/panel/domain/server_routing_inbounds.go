package domain

import (
	"context"

	"mikan/internal/panel/store/db"
)

// DropRoutingInbounds takes the inbounds of ids out of every rule of the server's routing
// that names them, on the transaction that deletes them: a rule that named an inbound gone
// could not be saved again. A rule left with none of its inbounds is switched off, since an
// empty list would match the traffic of every inbound. It returns the rules it changed.
func DropRoutingInbounds(ctx context.Context, q *db.Queries, ids []int64, at int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return q.DropRoutingRuleInbounds(ctx, db.DropRoutingRuleInboundsParams{Ids: ids, At: at})
}
