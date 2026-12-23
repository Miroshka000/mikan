package storetest

import (
	"context"
	"database/sql/driver"

	"github.com/jackc/pgx/v5/stdlib"

	"mikan/internal/panel/store"
)

// WithFault opens a second store on st's database whose every statement goes past fault
// first: an error from it fails the statement in PostgreSQL's place, nil sends it on. A test
// makes the database fail on cue with it where PostgreSQL would only now and then (a
// serialization failure on one statement of a transaction). fault sees sqlc's statements by
// their text, which starts with "-- name: <Query> ". Close the store before st.
func WithFault(ctx context.Context, st *store.Store, fault func(query string) error) (*store.Store, error) {
	return beside(ctx, st, func(pc *stdlib.Conn) driver.Conn { return &faultConn{Conn: pc, fault: fault} })
}

// faultConn is pgx's connection with fault asked before each statement.
type faultConn struct {
	*stdlib.Conn
	fault func(query string) error
}

func (c *faultConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.fault(query); err != nil {
		return nil, err
	}
	return c.Conn.ExecContext(ctx, query, args)
}

func (c *faultConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.fault(query); err != nil {
		return nil, err
	}
	return c.Conn.QueryContext(ctx, query, args)
}
