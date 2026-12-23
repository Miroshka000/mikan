package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
)

// MigrateResult is what Migrate did: the schema versions before and after it.
type MigrateResult struct {
	Before, After int64
}

// Migrate applies the PostgreSQL migrations; it refuses to run beside a running panel, and
// on data still in SQLite (checkLegacy).
func Migrate(ctx context.Context, dsn, dataDir string) (MigrateResult, error) {
	var res MigrateResult
	conn, err := connectPostgres(ctx, dsn, maintenanceSession)
	if err != nil {
		return res, err
	}
	defer conn.Close()
	guard, err := conn.Conn(ctx)
	if err != nil {
		return res, err
	}
	defer guard.Close()
	unlock, err := lockOffline(ctx, guard)
	if err != nil {
		return res, err
	}
	defer unlock()
	if err := recoverRestore(ctx, conn); err != nil {
		return res, err
	}
	if err := checkLegacy(ctx, conn, dataDir); err != nil {
		return res, err
	}
	if res.Before, err = schemaVersion(ctx, conn); err != nil {
		return res, err
	}
	// Asked for before the update: an error once the new schema is in would send the installer
	// back to the release before, which does not start on it.
	latest, err := LatestMigration(ctx, conn)
	if err != nil {
		return res, err
	}
	if err := migrateUp(ctx, conn, postgresFS); err != nil {
		return res, err
	}
	res.After = latest
	return res, nil
}

// openMaintenance opens maintenance connections, after bringing back what an interrupted
// restore set aside.
func openMaintenance(ctx context.Context, dsn string) (*sql.DB, error) {
	conn, err := connectPostgres(ctx, dsn, maintenanceSession)
	if err != nil {
		return nil, err
	}
	if err := recoverRestore(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// migrateUp applies every pending PostgreSQL migration and makes the schema's functions and
// triggers after them (installRoutines), all in one transaction (inMigrationTx): an update that
// fails leaves the schema and the data of the release before.
func migrateUp(ctx context.Context, conn *sql.DB, fsys fs.FS) error {
	return inMigrationTx(ctx, conn, func(db *sql.DB) error {
		p, err := newProvider(ctx, db, fsys)
		if err != nil {
			return err
		}
		_, err = p.Up(ctx)
		// Goose calls it a partial migration, which it is not here.
		var failed *goose.PartialError
		if errors.As(err, &failed) {
			return fmt.Errorf("PostgreSQL migration %d failed, the schema stays as it was: %w", failed.Failed.Source.Version, failed.Err)
		}
		if err != nil {
			return fmt.Errorf("PostgreSQL migrations: %w", err)
		}
		return installRoutines(ctx, db)
	})
}

// schemaVersion is the applied PostgreSQL migration version.
func schemaVersion(ctx context.Context, conn *sql.DB) (int64, error) {
	p, err := postgresProvider(ctx, conn, postgresFS)
	if err != nil {
		return 0, err
	}
	return p.GetDBVersion(ctx)
}
