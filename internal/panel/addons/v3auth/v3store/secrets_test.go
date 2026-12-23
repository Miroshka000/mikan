package v3store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// sealedAs is a secret as a keyring gives it, by bytes no key ever sealed: each of fill.
func sealedAs(name string, fill byte) SealedSecret {
	return SealedSecret{Name: name, KeyID: "0123456789abcdef", Nonce: bytes.Repeat([]byte{fill}, 12), Ciphertext: bytes.Repeat([]byte{fill}, 20)}
}

// putSecrets writes secrets of iid by the admin by in a transaction of its own.
func putSecrets(st *store.Store, s *Secrets, iid string, by int64, secrets ...SealedSecret) error {
	return st.Tx(context.Background(), func(q *db.Queries) error { return s.Put(context.Background(), q, iid, secrets, by) })
}

// auditLines are the lines of the journal with action, their details as text, oldest first.
func auditLines(t *testing.T, st *store.Store, action string) []string {
	t.Helper()
	rows, err := st.DB.QueryContext(context.Background(), `SELECT coalesce(admin_id, 0) || ' ' || target_type || ' ' || target_id || ' ' || details
		FROM audit_log WHERE action = $1 ORDER BY id`, action)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// The secrets of a save are written at once, each over the value it had, with who entered them,
// when, and one line of the journal that has their names alone. A clearing tells of those that
// had a value, and one that found none writes no line. Another installation's stay.
func TestSecretsAreKeptByName(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "shop", 3)
	now := worldStart
	s := NewSecrets(st.Q, func() time.Time { return now })
	for iid, secrets := range map[string][]SealedSecret{"subs": {sealedAs("api_key", 1), sealedAs("hook", 2)}, "shop": {sealedAs("api_key", 3)}} {
		if err := putSecrets(st, s, iid, 1, secrets...); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(time.Minute)
	if err := putSecrets(st, s, "subs", 0, sealedAs("hook", 4)); err != nil {
		t.Fatal(err)
	}

	wantSecret := func(iid string, want SealedSecret, at time.Time) {
		t.Helper()
		got, err := s.Sealed(ctx, iid, []string{want.Name, "none"})
		if err != nil || len(got) != 1 || got[0].Name != want.Name || got[0].KeyID != want.KeyID || !bytes.Equal(got[0].Nonce, want.Nonce) ||
			!bytes.Equal(got[0].Ciphertext, want.Ciphertext) || !got[0].SetAt.Equal(at) {
			t.Errorf("%s of %s: %+v, %v", want.Name, iid, got, err)
		}
	}
	wantSecret("subs", sealedAs("api_key", 1), worldStart)
	wantSecret("subs", sealedAs("hook", 4), now)
	wantSecret("shop", sealedAs("api_key", 3), worldStart)
	if n := countRows(t, st, `SELECT count(*) FROM addon_secrets WHERE set_by = 1`); n != 2 {
		t.Errorf("%d secrets entered by the admin, want the 2 the panel did not write over", n)
	}

	clearNames := func(names ...string) {
		t.Helper()
		if err := st.Tx(ctx, func(q *db.Queries) error { return s.Clear(ctx, q, "subs", names, 1) }); err != nil {
			t.Fatal(err)
		}
	}
	clearNames("hook", "none", "api_key")
	clearNames("hook")
	clearNames()
	if got, err := s.Sealed(ctx, "subs", []string{"api_key", "hook"}); err != nil || len(got) != 0 {
		t.Errorf("after the clearing: %+v, %v", got, err)
	}
	wantSecret("shop", sealedAs("api_key", 3), worldStart)
	set := auditLines(t, st, "addon.secret_set")
	if want := `1 addon subs {"secrets":["api_key","hook"]}`; !slices.Contains(set, want) || len(set) != 3 || set[2] != `0 addon subs {"secrets":["hook"]}` {
		t.Errorf("lines of the saves %q", set)
	}
	if got := auditLines(t, st, "addon.secret_cleared"); !slices.Equal(got, []string{`1 addon subs {"secrets":["api_key","hook"]}`}) {
		t.Errorf("lines of the clearings %q", got)
	}
}

// A secret is written for a living installation of protocol 3 alone, and refused without a trace
// for any other: a removed one's would wait for the pair to install again (§9.4), and one of v1
// or v2 only keeps what step 10 left it.
func TestPutSecretsNeedsALivingInstallation(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "legacy", 2)
	addInstall(t, st, "gone", 3)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 1 WHERE iid = 'gone'`)
	s := NewSecrets(st.Q, time.Now)
	for _, iid := range []string{"legacy", "gone", "none"} {
		if err := putSecrets(st, s, iid, 0, sealedAs("api_key", 1)); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s: %v", iid, err)
		}
	}
	if n := countRows(t, st, `SELECT (SELECT count(*) FROM addon_secrets) + (SELECT count(*) FROM audit_log)`); n != 0 {
		t.Errorf("%d rows written", n)
	}
}

// putInWorld saves a secret of the world's installation in q, removeInWorld removes the
// installation, both by the admin 1.
func putInWorld(w *grantWorld, q *db.Queries) error {
	return NewSecrets(w.st.Q, w.clock).Put(context.Background(), q, worldIID, []SealedSecret{sealedAs("api_key", 1)}, 1)
}

func removeInWorld(w *grantWorld, q *db.Queries) error {
	_, err := w.grants.Remove(context.Background(), q, worldIID, 1)
	return err
}

// wantNoSecrets commits first, which second waits for, and fails the test unless second ends with
// want and leaves no secret.
func wantNoSecrets(t *testing.T, w *grantWorld, first *sql.Tx, second <-chan error, want error) {
	t.Helper()
	waitBlocked(t, w.st, first, second)
	if err := first.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, want) {
		t.Errorf("the second: %v, want %v", err, want)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_secrets`); n != 0 {
		t.Errorf("%d secrets of a removed installation", n)
	}
}

// Secrets saved while the installation is being removed wait for the removal and find it done
// (§9.4), whatever the isolation of the save.
func TestSecretsWaitForARemoval(t *testing.T) {
	for name, tx := range map[string]func(*store.Store, context.Context, func(*db.Queries) error) error{
		"serializable": (*store.Store).Tx, "read committed": (*store.Store).TxRC,
	} {
		t.Run(name, func(t *testing.T) {
			w := newGrantWorld(t)
			removal := beginSerializable(t, w.st)
			if err := removeInWorld(w, w.st.Q.WithTx(removal)); err != nil {
				t.Fatal(err)
			}
			save := make(chan error, 1)
			go func() { save <- tx(w.st, context.Background(), func(q *db.Queries) error { return putInWorld(w, q) }) }()
			wantNoSecrets(t, w, removal, save, v3auth.ErrNotFound)
		})
	}
}

// A removal that comes while secrets are saved waits for them and takes them along (§9.4),
// whatever the isolation of the save: nothing is left for the pair installed again.
func TestARemovalWaitsForSecrets(t *testing.T) {
	for _, level := range []sql.IsolationLevel{sql.LevelSerializable, sql.LevelReadCommitted} {
		t.Run(level.String(), func(t *testing.T) {
			w := newGrantWorld(t)
			save, err := w.st.DB.BeginTx(context.Background(), &sql.TxOptions{Isolation: level})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = save.Rollback() }) // committed by the test, or rolled back here
			if err := putInWorld(w, w.st.Q.WithTx(save)); err != nil {
				t.Fatal(err)
			}
			removal := make(chan error, 1)
			go func() { removal <- w.tx(func(q *db.Queries) error { return removeInWorld(w, q) }) }()
			wantNoSecrets(t, w, save, removal, nil)
		})
	}
}

// The terms a value is kept with follow the window of consent: what an update changes in a secret of the
// build in force the window tells, and a secret the build before had not is new in it. So a value entered
// for one use is not there for another that came by way of a version without the secret, or in place of
// an update that never ran, and a way back finds it (§9.3).
func TestTermsOfASecretFollowTheConsent(t *testing.T) {
	const hosts, in = `"hosts": ["api.acme.dev"]`, `, "inject": {"header": "X-Key"}`
	const none, ref, value, elsewhere = ``, `{"title": {"en": "Key"}, ` + hosts + in + `}`, `{"title": {"en": "Key"}, "delivery": "value"}`,
		`{"title": {"en": "Key"}, "hosts": ["api.acme.dev", "evil.example.com"]` + in + `}`
	for name, c := range map[string]struct {
		builds  []string // how each version declares the secret, the first the one it is entered for
		waiting int      // the one of builds that does not come to run, 0 for none
		keeps   bool
	}{
		"an update that lets the addon see it": {[]string{ref, value}, 0, true},
		"the same by way of a version without": {[]string{ref, none, value}, 0, false},
		"another host by the same way":         {[]string{ref, none, elsewhere}, 0, false},
		"the way back":                         {[]string{ref, none, ref}, 0, true},
		"the way back over an update that did": {[]string{ref, none, value, ref}, 0, true},
		"an update in place of one":            {[]string{ref, none, value, ref}, 2, true},
		"entered for an update that never ran": {[]string{none, ref, elsewhere}, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newGrantWorld(t)
			enter := func(secret string) {
				terms, err := spec.SecretTerms(declaredKey(t, secret))
				if err != nil {
					t.Fatal(err)
				}
				sealed := sealedAs("api_key", 1)
				sealed.Terms = terms
				if err := putSecrets(w.st, NewSecrets(w.st.Q, w.clock), worldIID, 0, sealed); err != nil {
					t.Fatal(err)
				}
			}
			entered := false
			for i, secret := range c.builds {
				version := fmt.Sprintf("2.%d.0", i)
				w.approve(v3auth.SlotNext, "sha256:"+version, storeManifest(t, w.st, keyManifest(version, secret), worldRef, version, publisherFP), readAll())
				if c.waiting == 0 || i != c.waiting {
					w.run(i+2, "sha256:"+version)
					w.session(i + 2)
				}
				if !entered && secret != none {
					enter(secret)
					entered = true
				}
			}
			kept, err := NewSecrets(w.st.Q, w.clock).Sealed(t.Context(), worldIID, []string{"api_key"})
			if err != nil || len(kept) != 1 {
				t.Fatalf("%+v, %v", kept, err)
			}
			if keeps, err := spec.SecretKeeps(kept[0].Terms, declaredKey(t, c.builds[len(c.builds)-1])); err != nil || keeps != c.keeps {
				t.Errorf("the last version has the value: %t, %v, by the terms %s", keeps, err, kept[0].Terms)
			}
		})
	}
}

// keyManifest is a whole manifest of the world's addon at version that declares secret as api_key, none
// for "".
func keyManifest(version, secret string) []byte {
	if secret != "" {
		secret = `, "secrets": {"api_key": ` + secret + `}`
	}
	return []byte(`{"manifest": 3, "ref": "` + worldRef + `", "version": "` + version + `", "name": {"en": "Subs"}, "description": {"en": "Subs"},
		"publisher": {"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "container", "image": "ghcr.io/acme/subs", "digest": "sha256:` + strings.Repeat("ab", 32) + `"},
		"egress": [{"host": "api.acme.dev"}, {"host": "evil.example.com"}]` + secret + `}`)
}

// declaredKey is api_key as keyManifest reads with secret.
func declaredKey(t *testing.T, secret string) manifest.Secret {
	t.Helper()
	m, err := manifest.Parse(keyManifest("1.0.0", secret))
	if err != nil {
		t.Fatal(err)
	}
	return m.Secrets["api_key"]
}

// secretsManifest is the manifest of ref at version that declares secrets by names, with an
// escaped NUL in its text, which JSON takes and PostgreSQL's does not.
func secretsManifest(ref, version string, names ...string) []byte {
	declared := make([]string, len(names))
	for i, name := range names {
		declared[i] = fmt.Sprintf(`%q: {"title": {"en": "a\u0000b"}}`, name)
	}
	return []byte(fmt.Sprintf(`{"manifest": 3, "ref": %q, "version": %q, "secrets": {%s}}`, ref, version, strings.Join(declared, ", ")))
}

// addSecretsManifest stores secretsManifest of acme/<iid> and gives its hex sha256.
func addSecretsManifest(t *testing.T, st *store.Store, iid, version string, names ...string) string {
	t.Helper()
	ref := "acme/" + iid
	return storeManifest(t, st, secretsManifest(ref, version, names...), ref, version, publisherFP)
}

// addSlot gives iid a slot of a grant of the build of manifest.
func addSlot(t *testing.T, st *store.Store, iid string, slot v3auth.GrantSlot, manifest string) {
	t.Helper()
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
		VALUES ($1, $2, 1, 'active', 'sha256:' || $3, $3, repeat('c', 64), 1)`, iid, string(slot), manifest)
}

// secretNames are the secrets kept as iid/name, in order.
func secretNames(t *testing.T, st *store.Store) []string {
	t.Helper()
	rows, err := st.DB.QueryContext(context.Background(), `SELECT iid || '/' || name FROM addon_secrets ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

// The sweep takes a secret no manifest of its installation declares a term after it was
// entered. The build in force and the update approved both count, and so does the manifest of an
// installation that has no grant yet; one of a version the installation left does not. The
// manifest of one addon that does not read keeps the secrets of that addon alone, and the error
// names it.
func TestSweepSecretsNoManifestDeclares(t *testing.T) {
	st := openStore(t)
	now := worldStart
	old := now.Add(-secretKeep).Unix()

	addInstall(t, st, "subs", 3) // its first version, which it left, declares none
	addSlot(t, st, "subs", v3auth.SlotCurrent, addSecretsManifest(t, st, "subs", "1.5.0", "current", "both"))
	addSlot(t, st, "subs", v3auth.SlotNext, addSecretsManifest(t, st, "subs", "1.6.0", "next", "both"))
	addSecretsManifest(t, st, "subs", "1.3.0", "past")
	for _, name := range []string{"current", "next", "both", "past", "unknown"} {
		addSecretRow(t, st, "subs", name, "0123456789abcdef", old)
	}
	addSecretRow(t, st, "subs", "just_entered", "0123456789abcdef", old+1)

	addInstall(t, st, "waits", 3)
	exec(t, st, `UPDATE addon_installs SET state = 'pending_consent', manifest_sha256 = $1 WHERE iid = 'waits'`,
		addSecretsManifest(t, st, "waits", "2.0.0", "asked"))
	addSecretRow(t, st, "waits", "asked", "0123456789abcdef", old)
	addSecretRow(t, st, "waits", "not_asked", "0123456789abcdef", old)

	addInstall(t, st, "broken", 3)
	addSlot(t, st, "broken", v3auth.SlotCurrent, storeManifest(t, st, []byte(`{"secrets": ["a list"]}`), "acme/broken", "9.0.0", publisherFP))
	addSecretRow(t, st, "broken", "api_key", "0123456789abcdef", old)

	addInstall(t, st, "gone", 3)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = $1, manifest_sha256 = $2 WHERE iid = 'gone'`, now.Unix(),
		addSecretsManifest(t, st, "gone", "2.0.0", "api_key"))
	addSecretRow(t, st, "gone", "api_key", "0123456789abcdef", old)

	addInstall(t, st, "later", 3) // of OAuth 2, which waits for its phase: the admin was not asked about it
	addSlot(t, st, "later", v3auth.SlotCurrent, storeManifest(t, st, []byte(`{"secrets": {"usable": {"title": {"en": "a"}},
		"api_key": {"title": {"en": "a"}, "oauth2": {"authorize_url": "https://acme.dev/a", "token_url": "https://acme.dev/t"}}}}`), "acme/later", "1.1.0", publisherFP))
	addSecretRow(t, st, "later", "api_key", "0123456789abcdef", old)
	addSecretRow(t, st, "later", "usable", "0123456789abcdef", old)

	err := Sweep(context.Background(), st.Q, now)
	if err == nil || !strings.Contains(err.Error(), `"broken"`) || strings.Contains(err.Error(), `"subs"`) {
		t.Errorf("the sweep over a manifest that does not read: %v", err)
	}
	want := []string{"broken/api_key", "later/usable", "subs/both", "subs/current", "subs/just_entered", "subs/next", "waits/asked"}
	if got := secretNames(t, st); !slices.Equal(got, want) {
		t.Errorf("after the sweep %q, want %q", got, want)
	}
}

// An update that no longer declares a secret leaves it for the way back, however long ago it was
// entered: the term runs from the change of the build, and only past it the secret goes.
func TestSweepSecretsWaitsForAWayBack(t *testing.T) {
	st := openStore(t)
	updated := worldStart
	addInstall(t, st, "subs", 3)
	addSlot(t, st, "subs", v3auth.SlotCurrent, addSecretsManifest(t, st, "subs", "1.6.0", "renamed"))
	exec(t, st, `UPDATE addon_installs SET updated_at = $1 WHERE iid = 'subs'`, updated.Unix())
	addSecretRow(t, st, "subs", "api_key", "0123456789abcdef", updated.Add(-90*24*time.Hour).Unix())
	for _, step := range []struct {
		after time.Duration
		want  []string
	}{{secretKeep - time.Second, []string{"subs/api_key"}}, {secretKeep, nil}} {
		if err := Sweep(context.Background(), st.Q, updated.Add(step.after)); err != nil {
			t.Fatal(err)
		}
		if got := secretNames(t, st); !slices.Equal(got, step.want) {
			t.Errorf("%s after the update %q, want %q", step.after, got, step.want)
		}
	}
}

// The sweep goes over every installation, a page at a time.
func TestSweepSecretsOfManyInstallations(t *testing.T) {
	st := openStore(t)
	const installs = 2*secretPage + 1
	exec(t, st, `INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
		SELECT encode(sha256(body), 'hex'), body, ref, '1.0.0', 1 FROM (
			SELECT 'local/i' || n AS ref, convert_to('{"ref": "local/i' || n || '", "secrets": {"kept": {}}}', 'UTF8') AS body
			FROM generate_series(1, $1::INT) n) m`, installs)
	exec(t, st, `INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT split_part(ref, '/', 2), ref, 'local', 3, version, 'sha256:x', sha256, 'local', 'running', 1, 1 FROM addon_manifests`)
	exec(t, st, `INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, set_at)
		SELECT iid, name, repeat('0', 16), decode(repeat('00', 12), 'hex'), decode(repeat('00', 17), 'hex'), 1
		FROM addon_installs, unnest(ARRAY['kept', 'dropped']) AS name`)

	if err := Sweep(context.Background(), st.Q, worldStart); err != nil {
		t.Fatal(err)
	}
	if kept, dropped := countRows(t, st, `SELECT count(*) FROM addon_secrets WHERE name = 'kept'`),
		countRows(t, st, `SELECT count(*) FROM addon_secrets WHERE name = 'dropped'`); kept != installs || dropped != 0 {
		t.Errorf("%d of %d declared secrets left, %d of the others", kept, installs, dropped)
	}
}

// What changed since the sweep read the manifests stands: an update approved meanwhile that
// declares a secret keeps it, and so does the admin who entered its value again.
func TestSweepSecretsLeavesWhatCameMeanwhile(t *testing.T) {
	for name, meanwhile := range map[string]func(t *testing.T, st *store.Store){
		"an approval": func(t *testing.T, st *store.Store) {
			addSlot(t, st, "subs", v3auth.SlotNext, addSecretsManifest(t, st, "subs", "1.6.0", "back"))
		},
		"a new value": func(t *testing.T, st *store.Store) {
			if err := putSecrets(st, NewSecrets(st.Q, func() time.Time { return worldStart }), "subs", 0, sealedAs("back", 9)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := openStore(t)
			addInstall(t, st, "subs", 3)
			addSlot(t, st, "subs", v3auth.SlotCurrent, addSecretsManifest(t, st, "subs", "1.5.0"))
			addSecretRow(t, st, "subs", "back", "0123456789abcdef", 1)
			came := false
			traced, err := storetest.WithFault(context.Background(), st, func(query string) error {
				if strings.HasPrefix(query, "-- name: DeleteUndeclaredAddonSecrets ") && !came {
					came = true
					meanwhile(t, st)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { traced.Close() })

			if err := Sweep(context.Background(), traced.Q, worldStart); err != nil {
				t.Fatal(err)
			}
			if got := secretNames(t, st); !came || !slices.Equal(got, []string{"subs/back"}) {
				t.Errorf("after the sweep %q; it came to delete: %v", got, came)
			}
		})
	}
}
