package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/jackc/pgx/v5"
	"github.com/metacubex/age"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgbackup"
)

// newDatabase makes a database of its own on the test server, in the public schema like
// an installation's, and drops it at the end.
func newDatabase(t *testing.T, label string) string {
	t.Helper()
	ctx := context.Background()
	base := os.Getenv("MIKAN_TEST_DATABASE_URL")
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close(context.Background()) })
	name := fmt.Sprintf("mikan_%s_%d", label, time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Skip("CREATE DATABASE is not permitted here:", err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)") })
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// dumpInTelegram is the dump in the copy of the database of dsn the panel sends to Telegram: made,
// packed and encrypted by the panel, then decrypted and unpacked as an admin does on a new server.
func dumpInTelegram(t *testing.T, dsn, dir string) string {
	t.Helper()
	const pass = "a long enough passphrase for the test"
	t.Setenv("MIKAN_DATABASE_URL", dsn)
	t.Setenv("MIKAN_DATA_DIR", dir)
	path, _, err := tgbackup.Make(context.Background(), func(ctx context.Context, p string) error { return databaseCmd(ctx, []string{"backup", p}) },
		t.TempDir(), pass, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// age -d -o mikan.tar.gz …, then what mikan restore unpacks.
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := age.NewScryptIdentity(pass)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := age.Decrypt(bytes.NewReader(file), id)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(plain)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			t.Fatal("no dump in the copy:", err)
		}
		if h.Name != "data/panel/backup.dump" {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		dump := filepath.Join(t.TempDir(), "restore.dump")
		if err := os.WriteFile(dump, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return dump
	}
}

// restoredElsewhere is the database of a freshly installed server, its own with the current schema
// and defaults before, that dump was restored on.
func restoredElsewhere(t *testing.T, dump string) *store.Store {
	t.Helper()
	ctx := context.Background()
	dsn, dir := newDatabase(t, "new"), t.TempDir()
	fresh, err := store.OpenPostgres(ctx, dir, dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.Q.SetSetting(ctx, db.SetSettingParams{Key: "brand", Value: `"New install"`}); err != nil {
		t.Fatal(err)
	}
	fresh.Close()
	t.Setenv("MIKAN_DATABASE_URL", dsn)
	t.Setenv("MIKAN_DATA_DIR", dir)
	if err := databaseCmd(ctx, []string{"restore", dump}); err != nil {
		t.Fatal(err)
	}
	live, err := store.OpenPostgres(ctx, dir, dsn, store.Options{})
	if err != nil {
		t.Fatal("the restored database does not start:", err)
	}
	t.Cleanup(func() { live.Close() })
	return live
}

// The whole way of a Telegram backup: made on one server by the panel (pg_dump through
// `mikan database backup`), packed and encrypted, then on a freshly installed server
// decrypted, unpacked and restored by `mikan database restore` (pg_restore and the
// migrations), and the new server's panel starts on the old data.
func TestTelegramBackupRestoresOnANewServer(t *testing.T) {
	if _, err := exec.LookPath("pg_dump"); err != nil {
		t.Skip("pg_dump is not installed")
	}
	ctx := context.Background()

	// The old server, with data of its own.
	oldDSN, oldDir := newDatabase(t, "old"), t.TempDir()
	oldStore, err := store.OpenPostgres(ctx, oldDir, oldDSN, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer oldStore.Close()
	for k, v := range map[string]string{"brand": `"Old VPN"`, "domain": `"old.example.com"`, "public_host": `"203.0.113.10"`} {
		if err := oldStore.Q.SetSetting(ctx, db.SetSettingParams{Key: k, Value: v}); err != nil {
			t.Fatal(err)
		}
	}
	// The panel starts on the new server with the old server's data, migrated.
	live := restoredElsewhere(t, dumpInTelegram(t, oldDSN, oldDir))
	for k, want := range map[string]string{"brand": `"Old VPN"`, "domain": `"old.example.com"`, "public_host": `"203.0.113.10"`} {
		if v, err := live.Q.GetSetting(ctx, k); err != nil || v != want {
			t.Errorf("%s on the new server: %s %v, want %s", k, v, err, want)
		}
	}
	var applied, latest int64
	if err := live.DB.QueryRowContext(ctx, "SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&applied); err != nil {
		t.Fatal(err)
	}
	// The binary's latest migration, SQL or Go, as the store migrates (not the files alone).
	if latest, err = store.LatestMigration(ctx, live.DB); err != nil {
		t.Fatal(err)
	}
	if applied != latest {
		t.Errorf("schema version %d after the restore, the binary's latest migration is %d", applied, latest)
	}
}

// The copy in Telegram has the secrets of the addons encrypted and not the master key, which is a
// file of the server (spec §9.3). So a new server, with a key of its own, asks for them again; with
// the old server's key brought along they are there.
func TestTelegramBackupKeepsTheAddonsSecretsSealed(t *testing.T) {
	if _, err := exec.LookPath("pg_dump"); err != nil {
		t.Skip("pg_dump is not installed")
	}
	ctx := context.Background()
	const value = "a-value-to-look-for"
	dsn, dir := newDatabase(t, "old"), t.TempDir()
	old, err := store.OpenPostgres(ctx, dir, dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	for _, q := range []string{
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/crm', '1.0.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT 'crm', ref, 'local', 3, version, 'sha256:b', sha256, 'local', 'running', 1, 1 FROM addon_manifests`,
	} {
		if _, err := old.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	secretsOf := func(st *store.Store, digits string) *v3secrets.Service {
		keys, err := v3secrets.NewKeyring(strings.Repeat(digits, 32))
		if err != nil {
			t.Fatal(err)
		}
		return v3secrets.NewService(keys, v3store.NewSecrets(st.Q, time.Now))
	}
	if err := old.Tx(ctx, func(q *db.Queries) error {
		return secretsOf(old, "0a").Put(ctx, q, "crm", map[string]string{"api_key": value}, nil, 0)
	}); err != nil {
		t.Fatal(err)
	}
	var sealed string
	if err := old.DB.QueryRowContext(ctx, `SELECT encode(ciphertext, 'hex') FROM addon_secrets`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}

	dump := dumpInTelegram(t, dsn, dir)
	script, err := exec.CommandContext(ctx, "pg_restore", "--file=-", dump).Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(script, []byte(sealed)) {
		t.Error("the search does not see the secret in the dump")
	}
	for form, piece := range map[string]string{"as it is": value, "in hex": hex.EncodeToString([]byte(value)), "of the master key": strings.Repeat("0a", 32)} {
		if bytes.Contains(script, []byte(piece)) {
			t.Errorf("the dump has the value %s", form)
		}
	}

	live := restoredElsewhere(t, dump)
	state := func(s *v3secrets.Service) v3secrets.State {
		states, err := s.State(ctx, "crm", map[string]manifest.Secret{"api_key": {}})
		if err != nil {
			t.Fatal(err)
		}
		return states["api_key"].State
	}
	elsewhere, brought := secretsOf(live, "0b"), secretsOf(live, "0a")
	if got := state(elsewhere); got != v3secrets.StateReenter {
		t.Errorf("by the new server's key: %s", got)
	}
	if got, err := elsewhere.Unreadable(ctx); err != nil || got["crm"] != 1 {
		t.Errorf("secrets the new server cannot read: %v, %v", got, err)
	}
	if got := state(brought); got != v3secrets.StateSet {
		t.Errorf("by the old server's key: %s", got)
	}
	if got, err := brought.Values(ctx, "crm", []string{"api_key"}, nil); err != nil || got[0] != value {
		t.Errorf("by the old server's key: %q, %v", got, err)
	}
}
