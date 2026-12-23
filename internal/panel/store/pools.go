package store

import (
	"context"
	"database/sql"

	"mikan/internal/panel/store/db"
)

type addonContextKey struct{}

// ForAddon marks ctx as a request of an addon's: every statement and transaction of the store
// under it takes a connection of the addons' pool, whichever handler or service asks. An addon
// whose reads are slow then keeps other addons waiting at most, never the admin, a payment or
// the emergency stop of that very addon.
func ForAddon(ctx context.Context) context.Context {
	return context.WithValue(ctx, addonContextKey{}, true)
}

// pools are the panel's connections and the addons'; the context of a statement tells whose it is.
type pools struct {
	panel  *sql.DB
	addons *sql.DB
}

var _ db.DBTX = pools{}

func (p pools) of(ctx context.Context) *sql.DB {
	if p.addons != nil && ctx.Value(addonContextKey{}) != nil {
		return p.addons
	}
	return p.panel
}

func (p pools) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return p.of(ctx).ExecContext(ctx, query, args...)
}

func (p pools) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return p.of(ctx).PrepareContext(ctx, query)
}

func (p pools) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return p.of(ctx).QueryContext(ctx, query, args...)
}

func (p pools) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return p.of(ctx).QueryRowContext(ctx, query, args...)
}
