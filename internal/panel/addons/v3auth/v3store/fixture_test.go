package v3store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// manifestBody is the manifest of ref at version.
func manifestBody(ref, version string) []byte {
	return []byte(fmt.Sprintf(`{"manifest": 3, "ref": %q, "version": %q}`, ref, version))
}

// addManifest stores the signed manifest of ref at version, once, and gives its hex sha256.
func addManifest(t *testing.T, st *store.Store, ref, version string) string {
	t.Helper()
	return storeManifest(t, st, manifestBody(ref, version), ref, version, publisherFP)
}

// addManifestOf stores the manifest of ref at version that the publisher's key fp signed, once,
// and gives its hex sha256. Its body names the key: of the version addManifest stores, it is
// another manifest.
func addManifestOf(t *testing.T, st *store.Store, ref, version, fp string) string {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"manifest": 3, "ref": %q, "version": %q, "key": %q}`, ref, version, fp))
	return storeManifest(t, st, body, ref, version, fp)
}

// storeManifest stores body, the manifest of ref at version the key fp signed, once, and gives
// its hex sha256.
func storeManifest(t *testing.T, st *store.Store, body []byte, ref, version, fp string) string {
	t.Helper()
	sum := sha256Hex(body)
	exec(t, st, `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, 1) ON CONFLICT DO NOTHING`, sum, body, make([]byte, 64), ref, version, fp)
	return sum
}

// addLocalManifest stores build n of the admin's own unsigned addon local/<name>, rebuilt at
// one version (§3.2), and gives its hex sha256.
func addLocalManifest(t *testing.T, st *store.Store, name string, build int) string {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"manifest": 3, "ref": "local/%s", "build": %d}`, name, build))
	sum := sha256Hex(body)
	exec(t, st, `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES ($1, $2, $3, '0.1.0', 1)`,
		sum, body, "local/"+name)
	return sum
}

// addLocalInstall adds the installation of the admin's own unsigned addon local/<name>, which
// runs manifest.
func addLocalInstall(t *testing.T, st *store.Store, name, manifest string) {
	t.Helper()
	exec(t, st, `INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ($1, $2, 'local', 3, '0.1.0', $3, $4, 'local', 'running', 1, 1)`, name, "local/"+name, "sha256:"+name, manifest)
}

// countRows is the number a query of count(*) gives.
func countRows(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// addInstall adds an installation of protocol from the registry; the grant is the consent's
// work (step 5). One of protocol 3 runs the manifest of its version; one of v1 or v2, which
// step 10 keeps stopped, has none.
func addInstall(t *testing.T, st *store.Store, iid string, protocol int) {
	t.Helper()
	ref := "acme/" + iid
	var manifest any
	if protocol == 3 {
		manifest = addManifest(t, st, ref, "1.4.0")
	}
	exec(t, st, `INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind,
			manifest_sha256, epoch, created_at, updated_at)
		VALUES ($1, $2, $3, 'community', $4, '1.4.0', 'sha256:build', 'running', 'registry', $5, 1, 1, 1)`,
		iid, ref, publisherFP, protocol, manifest)
}

// addGrant gives iid the grant of its current build, approved in the owner's developer mode
// that lasts until devUntil; nil permissions are none.
func addGrant(t *testing.T, st *store.Store, iid string, permissions map[string]StoredPermission) {
	t.Helper()
	if permissions == nil {
		permissions = map[string]StoredPermission{}
	}
	doc, err := json.Marshal(permissions)
	if err != nil {
		t.Fatal(err)
	}
	manifest := addManifest(t, st, "acme/"+iid, "1.4.0")
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments,
			contacts_window_days, approved_at, dev_until)
		VALUES ($1, 'current', 7, 'active', 'sha256:build', $2, repeat('c', 64), $3, '{"users:grant": {"tariffs": [3]}}', 90, 1, $4)`,
		iid, manifest, string(doc), devUntil)
}

// addSource adds a source of addons as an admin does and gives its id.
func addSource(t *testing.T, st *store.Store) int64 {
	t.Helper()
	var id int64
	if err := st.DB.QueryRowContext(context.Background(), `INSERT INTO addon_sources (url, title, added_at)
		VALUES ('https://addons.example.com/index.json', 'Example', 1) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// devUntil is the end of the developer mode addGrant's grants were approved in.
const devUntil = 1_900_000_000

// publisherFP is the fingerprint of the publisher acme's key, in the one form of §2.3 (the
// example of §2.6); otherFP is another key of the same namespace.
const (
	publisherFP = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"
	otherFP     = "SHA256:giszrYfBSKCiClunzV68qmjTahjnqtFlVUkD9SyoJ1c"
)

func hashOf(token string) string { return secure.SHA256Hex(token) }

var bridgeAddr = netip.MustParseAddr("172.31.0.5")
