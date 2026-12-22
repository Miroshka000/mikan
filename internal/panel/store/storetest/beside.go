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

// beside opens a second store on st's schema, over pgx's connections as wrap gives them.
func beside(ctx context.Context, st *store.Store, wrap func(*stdlib.Conn) driver.Conn) (*store.Store, error) {
	var schema string
	if err := st.DB.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return nil, err
	}
	cfg, err := pgx.ParseConfig(withSearchPath(os.Getenv("MIKAN_TEST_DATABASE_URL"), schema))
	if err != nil {
		return nil, err
	}
	conn := sql.OpenDB(wrapConnector{Connector: stdlib.GetConnector(*cfg), wrap: wrap})
	return &store.Store{DB: conn, Q: db.New(conn)}, nil
}

// wrapConnector hands out pgx's connections as wrap gives them. A wrapper embeds pgx's, so
// that every interface of it database/sql asks for is there.
type wrapConnector struct {
	driver.Connector
	wrap func(*stdlib.Conn) driver.Conn
}

func (c wrapConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	pc, ok := conn.(*stdlib.Conn)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("storetest: pgx gave a %T, not its connection", conn)
	}
	return c.wrap(pc), nil
}
