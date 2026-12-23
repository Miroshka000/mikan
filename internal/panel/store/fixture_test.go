package store

import (
	"context"

	"mikan/internal/panel/store/testdb"
)

// OpenTest is storetest.Open for this package's own tests, which cannot import storetest
// (it imports store): a fresh database per fixture, dropped when the store closes.
func OpenTest(ctx context.Context, _ string) (*Store, error) {
	return testdb.Open(ctx, testdb.NewName(), OpenMigrated)
}
