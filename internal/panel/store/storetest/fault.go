package storetest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// WithFault opens a second store on st's schema whose every statement goes past fault
// first: an error from it fails the statement in PostgreSQL's place, nil sends it on. A test
// makes the database fail on cue with it where PostgreSQL would only now and then (a
// serialization failure on one statement of a transaction). fault sees sqlc's statements by
// their text, which starts with "-- name: <Query> ". Close the store before st.
func WithFault(ctx context.Context, st *store.Store, fault func(query string) error) (*store.Store, error) {
	var schema string
	if err := st.DB.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return nil, err
	}
	cfg, err := pgx.ParseConfig(withSearchPath(os.Getenv("MIKAN_TEST_DATABASE_URL"), schema))
	if err != nil {
		return nil, err
	}
	conn := sql.OpenDB(faultConnector{Connector: stdlib.GetConnector(*cfg), fault: fault})
	return &store.Store{DB: conn, Q: db.New(conn)}, nil
}

// faultConnector hands out pgx's connections with fault in front of their statements.
type faultConnector struct {
	driver.Connector
	fault func(query string) error
}

func (c faultConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	pc, ok := conn.(*stdlib.Conn)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("storetest: pgx gave a %T, not its connection", conn)
	}
	return &faultConn{Conn: pc, fault: c.fault}, nil
}

// faultConn is pgx's connection, every interface of it database/sql asks for included,
// with fault asked before each statement.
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
