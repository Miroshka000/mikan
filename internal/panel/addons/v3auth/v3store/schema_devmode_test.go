package v3store

import (
	"context"
	"slices"
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

// Each constraint of the developer mode and of the requests for scopes in 0105 refuses its bad
// row on its own. The term of the mode in the schema is v3auth.DevModeTerm, no longer and no
// shorter.
func TestSchemaOfDevModeRefusesBadRows(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	addInstall(t, st, "subs", 3)
	term := int64(v3auth.DevModeTerm.Seconds())
	exec(t, st, `INSERT INTO addon_dev_mode (admin_id, enabled_at, until) VALUES (1, 1, $1)`, 1+term)
	exec(t, st, `INSERT INTO addon_grant_requests (iid, scope, requested_at) VALUES ('subs', 'users:read', 1)`)
	for _, c := range []schemaCase{
		{"a mode past its term", `UPDATE addon_dev_mode SET until = $1`, []any{2 + term}, "addon_dev_mode_term"},
		{"a mode over before it began", `UPDATE addon_dev_mode SET until = enabled_at`, nil, "addon_dev_mode_term"},
		{"a mode of no admin", `UPDATE addon_dev_mode SET admin_id = 2`, nil, "addon_dev_mode_admin_id_fkey"},
		{"a request for nothing", `UPDATE addon_grant_requests SET scope = ''`, nil, "addon_grant_requests_scope_check"},
		{"a request of no installation", `UPDATE addon_grant_requests SET iid = 'gone'`, nil, "addon_grant_requests_iid_fkey"},
		{"words that are no object", `UPDATE addon_grant_requests SET why = '"please"'`, nil, "addon_grant_requests_why_check"},
		{"an answer of no kind", `UPDATE addon_grant_requests SET answer = 'maybe', answered_at = 1`, nil, "addon_grant_requests_answer_check"},
		{"an answer without its time", `UPDATE addon_grant_requests SET answer = 'denied'`, nil, "addon_grant_requests_answered_at"},
		{"a time of no answer", `UPDATE addon_grant_requests SET answered_at = 1`, nil, "addon_grant_requests_answered_at"},
		{"an admin of no answer", `UPDATE addon_grant_requests SET answered_by = 1`, nil, "addon_grant_requests_answered_by"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
}

// The answers the schema takes are the states v3auth names (TestSchemaTakesTheValuesGoNames).
func TestSchemaTakesTheAnswersGoNames(t *testing.T) {
	taken := checkValues(t, openStore(t), "addon_grant_requests_answer_check")
	named := declaredValues(t, "../request.go", "RequestPending")
	slices.Sort(taken)
	slices.Sort(named)
	if len(named) == 0 || !slices.Equal(taken, named) {
		t.Errorf("the schema takes %q, v3auth names %q", taken, named)
	}
}

// The admin's deletion takes his developer mode along and leaves his answers (§2.8, §4.8).
func TestSchemaOfDevModeWithoutItsAdmin(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	addInstall(t, st, "subs", 3)
	exec(t, st, `INSERT INTO addon_dev_mode (admin_id, enabled_at, until) VALUES (1, 1, 2)`)
	exec(t, st, `INSERT INTO addon_grant_requests (iid, scope, requested_at, answer, answered_at, answered_by) VALUES ('subs', 'users:read', 1, 'never', 2, 1)`)
	exec(t, st, `DELETE FROM admins WHERE id = 1`)
	if n := countRows(t, st, `SELECT count(*) FROM addon_dev_mode`); n != 0 {
		t.Fatalf("%d developer modes of no admin", n)
	}
	if n := countRows(t, st, `SELECT count(*) FROM addon_grant_requests WHERE answer = 'never' AND answered_by IS NULL`); n != 1 {
		t.Fatal("the answer went with its admin")
	}
}
