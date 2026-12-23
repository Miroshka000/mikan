package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/store/db"
)

// changeRow runs change, the one statement of an operation on the row it names, in the
// operation's transaction (store.Companion): a row that is not there is 404, and then nothing
// commits.
func (h *handlers) changeRow(ctx context.Context, change func(q *db.Queries) (int64, error)) error {
	return h.d.Store.TxRC(ctx, func(q *db.Queries) error {
		n, err := change(q)
		if err == nil && n == 0 {
			return huma.Error404NotFound("not_found")
		}
		return err
	})
}
