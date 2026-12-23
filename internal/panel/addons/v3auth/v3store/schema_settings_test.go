package v3store

import (
	"context"
	"testing"
)

// Each constraint of the settings in 0105 refuses its bad row on its own.
func TestSchemaOfSettingsRefusesBadRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	exec(t, st, `INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, updated_at) VALUES ('subs', 1, '{}', 1, 'ok', 1)`)
	for _, c := range []schemaCase{
		{"settings of no installation", `UPDATE addon_settings_v3 SET iid = 'gone'`, nil, "addon_settings_v3_iid_fkey"},
		{"a second row of one installation", `INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, updated_at)
			VALUES ('subs', 2, '{}', 1, 'ok', 1)`, nil, "addon_settings_v3_pkey"},
		{"a save that counts for none", `UPDATE addon_settings_v3 SET rev = 0`, nil, "addon_settings_v3_rev_check"},
		{"values that are no object", `UPDATE addon_settings_v3 SET values = '[]'`, nil, "addon_settings_v3_values_check"},
		{"a grant of no rev", `UPDATE addon_settings_v3 SET grant_rev = 0`, nil, "addon_settings_v3_grant_rev_check"},
		{"an outcome of no kind", `UPDATE addon_settings_v3 SET verified = ''`, nil, "addon_settings_v3_verified_check"},
		{"problems that are no list", `UPDATE addon_settings_v3 SET problems = '{}', verified = 'forced'`, nil, "addon_settings_v3_problems_check"},
		{"problems of values the addon took", `UPDATE addon_settings_v3 SET problems = '[{"code": "x"}]'`, nil, "addon_settings_v3_forced"},
		{"an admin there is not", `UPDATE addon_settings_v3 SET updated_by = 7`, nil, "addon_settings_v3_updated_by_fkey"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
	// The admin's deletion leaves what he saved.
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	exec(t, st, `UPDATE addon_settings_v3 SET updated_by = 1`)
	exec(t, st, `DELETE FROM admins`)
	if n := countRows(t, st, `SELECT count(*) FROM addon_settings_v3 WHERE updated_by IS NULL`); n != 1 {
		t.Fatal("the settings went with their admin")
	}
}
