package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The schemas of tests (storetest), one a fixture. PostgreSQL keeps the locks of all its
// transactions in one table, with room for 64 a connection it allows, and the tests open and
// close many fixtures at once on one server. To make the whole schema in a transaction takes a
// thousand locks and to drop it more than three thousand, so a fixture does both in pieces.

// OpenMigrated brings dsn's schema to this binary's version and opens it, without the
// SQLite check of OpenPostgres: for test fixtures (storetest), each in a schema
// of its own. cleanup runs after the store closes.
func OpenMigrated(ctx context.Context, dsn string, cleanup func() error) (*Store, error) {
	conn, err := connectPostgres(ctx, dsn, maintenanceSession)
	if err != nil {
		return nil, err
	}
	err = migrateEach(ctx, conn)
	if err == nil {
		err = ensureLocalNode(ctx, conn)
	}
	conn.Close()
	if err != nil {
		return nil, err
	}
	return openRuntime(ctx, dsn, cleanup)
}

// migrateEach makes the schema migrateUp does, with each migration committed on its own.
func migrateEach(ctx context.Context, conn *sql.DB) error {
	p, err := postgresProvider(ctx, conn, postgresFS)
	if err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("PostgreSQL migrations: %w", err)
	}
	return installRoutines(ctx, conn)
}

// tablesADrop is how many tables of a fixture go in one transaction.
const tablesADrop = 10

// DropSchema drops a fixture's schema from dsn's database with all it has.
func DropSchema(ctx context.Context, dsn, schema string) error {
	return withConn(ctx, dsn, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, "SELECT tablename FROM pg_tables WHERE schemaname = $1", schema)
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for i, table := range tables {
			tables[i] = quote(schema) + "." + quote(table)
		}
		for some := range slices.Chunk(tables, tablesADrop) {
			if _, err := c.Exec(ctx, "DROP TABLE IF EXISTS "+strings.Join(some, ", ")+" CASCADE"); err != nil {
				return err
			}
		}
		_, err = c.Exec(ctx, "DROP SCHEMA IF EXISTS "+quote(schema)+" CASCADE")
		return err
	})
}
