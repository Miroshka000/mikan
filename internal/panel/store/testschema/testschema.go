// Package testschema drops the schemas of the test fixtures: storetest's and those of the store
// package's own tests, which cannot import storetest. It stays out of the panel binary.
package testschema

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

// tablesAtOnce is how many tables one statement drops. A dropped table takes a lock for each of its
// indexes, constraints and defaults: the whole schema at once took 3400 of the 14000 or so a
// PostgreSQL of default settings has for everybody, and the packages of `go test ./...` drop theirs
// at the same time ("out of shared memory" in whichever of them asked next).
const tablesAtOnce = 20

// Drop drops schema, if it is there, with all in it.
func Drop(ctx context.Context, dsn, schema string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(context.WithoutCancel(ctx))
	statements, err := Statements(ctx, c, schema)
	if err != nil {
		return err
	}
	for _, sql := range statements {
		if _, err := c.Exec(ctx, sql); err != nil {
			return err
		}
	}
	return nil
}

// Statements are what drops schema when each is committed by itself, in this order: its tables a few
// at a time, then the rest.
func Statements(ctx context.Context, c *pgx.Conn, schema string) ([]string, error) {
	rows, err := c.Query(ctx, "SELECT tablename FROM pg_tables WHERE schemaname = $1 ORDER BY tablename", schema)
	if err != nil {
		return nil, err
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var statements []string
	for len(tables) > 0 {
		n := min(tablesAtOnce, len(tables))
		names := make([]string, n)
		for i, table := range tables[:n] {
			names[i] = pgx.Identifier{schema, table}.Sanitize()
		}
		statements = append(statements, "DROP TABLE IF EXISTS "+strings.Join(names, ", ")+" CASCADE")
		tables = tables[n:]
	}
	return append(statements, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"), nil
}
