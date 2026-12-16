package v3store

import (
	"context"
	"encoding/json"
	"net/netip"
	"testing"

	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// openStore is a fresh schema migrated to the latest version, dropped with the test.
func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func exec(t *testing.T, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// addInstall adds an installation of protocol; the grant is the consent's work (step 5).
func addInstall(t *testing.T, st *store.Store, iid string, protocol int) {
	t.Helper()
	exec(t, st, `INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, epoch, created_at, updated_at)
		VALUES ($1, 'acme/' || $1, 'SHA256:fp', 'community', $2, '1.4.0', 'sha256:build', 'running', 1, 1, 1)`, iid, protocol)
}

func addGrant(t *testing.T, st *store.Store, iid, state string, permissions map[string]StoredPermission) {
	t.Helper()
	doc, err := json.Marshal(permissions)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, rev, state, digest, permissions, segments, contacts_window_days, approved_at, dev_mode)
		VALUES ($1, 7, $2, 'sha256:build', $3, '{"users:grant": {"tariffs": [3]}}', 90, 1, true)`, iid, state, string(doc))
}

func hashOf(token string) string { return secure.SHA256Hex(token) }

var bridgeAddr = netip.MustParseAddr("172.31.0.5")
