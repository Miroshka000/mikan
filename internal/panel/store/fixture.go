package store

import (
	"context"
	"database/sql"
	"fmt"
)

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
// In one transaction, as an update is, they hold a thousand locks by the end: four fixtures opened
// at once took half of what PostgreSQL has for everybody, with the other packages' beside them
// (testschema drops a schema in pieces for the same reason).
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

// Rewind empties the schema of conn and brings it to the migration version, as a panel of that release
// left it: for the tests of an update from there. The caller fills it and has Migrate do the rest.
func Rewind(ctx context.Context, conn *sql.DB, version int64) error {
	var schema string
	if err := conn.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DROP SCHEMA "+quote(schema)+" CASCADE; CREATE SCHEMA "+quote(schema)); err != nil {
		return err
	}
	p, err := postgresProvider(ctx, conn, postgresFS)
	if err != nil {
		return err
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		return fmt.Errorf("PostgreSQL migrations up to %d: %w", version, err)
	}
	return nil
}
