package v3paytest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/store"
)

// publisherFP is the fingerprint of the key the installations of the tests are signed with.
const publisherFP = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"

// Digest is the image of the build Install approves.
const Digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

// Manifest is the manifest of the official adapter id (testdata/addons-v3/payments).
func Manifest(t testing.TB, id string) []byte {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		body, err := os.ReadFile(filepath.Join(dir, "testdata", "addons-v3", "payments", "manifests", id+".json"))
		if err == nil {
			return body
		}
		up := filepath.Dir(dir)
		if up == dir {
			t.Fatalf("no manifest of the adapter %s above the test's directory", id)
		}
		dir = up
	}
}

// Store keeps body, the signed manifest of ref, in st and gives its hex sha256.
func Store(t testing.TB, st *store.Store, body []byte) string {
	t.Helper()
	var m struct {
		Ref     string `json:"ref"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	sum := hex.EncodeToString(digest[:])
	exec(t, st, `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, $4, $5, $6, 1)
		ON CONFLICT DO NOTHING`, sum, body, make([]byte, 64), m.Ref, m.Version, publisherFP)
	return sum
}

// Install puts the official adapter id into st, running with its grant in force. Nothing is saved in
// its form (Save), so its method is off.
func Install(t testing.TB, st *store.Store, id string) {
	t.Helper()
	sum := Store(t, st, Manifest(t, id))
	exec(t, st, `INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ($1, 'getmikan/' || $1::TEXT, $2, 'official', 3, '3.0.0', $3, $4, 'catalog', 'running', 1, 1)`, id, publisherFP, Digest, sum)
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, contacts_window_days, payment_provider, approved_at)
		VALUES ($1, 'current', 1, 'active', $2, $3, repeat('c', 64), 30, true, 1)`, id, Digest, sum)
}

// Secrets are the secrets the adapter id declares, as the panel takes values for them.
func Secrets(t testing.TB, id string) map[string]manifest.Secret {
	t.Helper()
	m, err := manifest.Parse(Manifest(t, id))
	if err != nil {
		t.Fatal(err)
	}
	return spec.UsableSecrets(m)
}

// Save has values, a JSON object, saved in the form of the adapter id, whose method is switched on or
// off with it.
func Save(t testing.TB, st *store.Store, id, values string, enabled bool) {
	t.Helper()
	exec(t, st, `INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, enabled, updated_at) VALUES ($1, 1, $2::TEXT::JSONB, 1, 'ok', $3, 1)
		ON CONFLICT (iid) DO UPDATE SET rev = addon_settings_v3.rev + 1, values = EXCLUDED.values, enabled = EXCLUDED.enabled`, id, values, enabled)
}

func exec(t testing.TB, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}
