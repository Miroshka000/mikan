package v3store

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"mikan/internal/panel/store"
)

// addSecretRow stores the secret name of iid as it is, bytes no key ever sealed: its key, last
// written at.
func addSecretRow(t *testing.T, st *store.Store, iid, name, keyID string, at int64) {
	t.Helper()
	exec(t, st, `INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, set_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		iid, name, keyID, make([]byte, 12), make([]byte, 17), at)
}

// Each constraint of addon_secrets refuses its bad row on its own (§9.3): the name is one a
// manifest may give, the key a key_id names, and nonce and ciphertext have the lengths
// AES-256-GCM gives a value of 1 to 8192 bytes, so that what no key could open is never kept.
func TestSchemaRefusesBadSecrets(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addSecretRow(t, st, "subs", "api_key", "0123456789abcdef", 1)
	name := func(name string) []any { return []any{name} }
	for _, c := range []schemaCase{
		{"no name", `UPDATE addon_secrets SET name = $1`, name(""), "addon_secrets_name_check"},
		{"a name in capitals", `UPDATE addon_secrets SET name = $1`, name("API_KEY"), "addon_secrets_name_check"},
		{"a name of a digit first", `UPDATE addon_secrets SET name = $1`, name("1key"), "addon_secrets_name_check"},
		{"a name with the separator of the additional data", `UPDATE addon_secrets SET name = $1`, name("a|b"), "addon_secrets_name_check"},
		{"a name of 65 characters", `UPDATE addon_secrets SET name = $1`, name(strings.Repeat("a", 65)), "addon_secrets_name_check"},
		{"a name with a line after it", `UPDATE addon_secrets SET name = $1`, name("api_key\n"), "addon_secrets_name_check"},
		{"a second value of a name", `INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, set_at)
			SELECT iid, name, key_id, nonce, ciphertext, 2 FROM addon_secrets`, nil, "addon_secrets_pkey"},
		{"a key id a digit short", `UPDATE addon_secrets SET key_id = '0123456789abcde'`, nil, "addon_secrets_key_id_check"},
		{"a key id in capitals", `UPDATE addon_secrets SET key_id = '0123456789ABCDEF'`, nil, "addon_secrets_key_id_check"},
		{"a nonce of 11 bytes", `UPDATE addon_secrets SET nonce = $1`, []any{make([]byte, 11)}, "addon_secrets_nonce_check"},
		{"a nonce of 13 bytes", `UPDATE addon_secrets SET nonce = $1`, []any{make([]byte, 13)}, "addon_secrets_nonce_check"},
		{"the tag of no value", `UPDATE addon_secrets SET ciphertext = $1`, []any{make([]byte, 16)}, "addon_secrets_ciphertext_check"},
		{"a value over 8192 bytes", `UPDATE addon_secrets SET ciphertext = $1`, []any{make([]byte, 8209)}, "addon_secrets_ciphertext_check"},
		{"a secret of no installation", `UPDATE addon_secrets SET iid = 'none'`, nil, "addon_secrets_iid_fkey"},
		{"a secret no admin of the panel set", `UPDATE addon_secrets SET set_by = 7`, nil, "addon_secrets_set_by_fkey"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
}

// What the constraints let through: the shortest and the longest value and name. A secret stays
// when the admin who set it is deleted, and goes with its installation's row.
func TestSchemaTakesGoodSecrets(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	for name, size := range map[string]int{"a": 17, strings.Repeat("a", 64): 8208} {
		exec(t, st, `INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, set_at, set_by)
			VALUES ('subs', $1, 'fedcba9876543210', $2, $3, 1, 1)`, name, make([]byte, 12), bytes.Repeat([]byte{0xff}, size))
	}
	exec(t, st, `DELETE FROM admins`)
	if n := countRows(t, st, `SELECT count(*) FROM addon_secrets WHERE set_by IS NULL`); n != 2 {
		t.Fatalf("%d of the 2 secrets outlive the admin who set them", n)
	}
	exec(t, st, `DELETE FROM addon_installs`)
	if n := countRows(t, st, `SELECT count(*) FROM addon_secrets`); n != 0 {
		t.Fatalf("%d secrets outlive their installation", n)
	}
}
