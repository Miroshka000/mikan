// Package storetest opens stores for tests, each on a PostgreSQL database of its own beside the
// disposable database MIKAN_TEST_DATABASE_URL names. It stays out of the panel binary.
package storetest

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"mikan/internal/panel/store"
	"mikan/internal/panel/store/testdb"
)

// Open gives each fixture its own PostgreSQL database, dropped when the store closes.
// Reopening the same directory uses the same database, like the old file-backed fixtures did.
func Open(ctx context.Context, dataDir string) (*store.Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir, ".test-postgres-database")
	name, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		name = []byte(testdb.NewName())
		err = os.WriteFile(path, name, 0o600)
	}
	if err != nil {
		return nil, err
	}
	return testdb.Open(ctx, string(name), store.OpenMigrated)
}
