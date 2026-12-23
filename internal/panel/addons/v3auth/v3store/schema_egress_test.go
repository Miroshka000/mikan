package v3store

import (
	"context"
	"slices"
	"testing"

	"mikan/internal/egress"
)

// addEgressRow is a row of the journal of what addons sent out that every column's constraint takes.
const addEgressRow = `INSERT INTO addon_egress_log (iid, hour, host, port, kind, result, conns, up, down, with_secret)
	VALUES ($1, $2, 'api.acme.dev', 443, 'proxy', 'ok', 1, 2, 3, 0)`

// Each constraint of the two tables of what addons send out (§6.9) refuses its bad row on its own.
func TestSchemaRefusesBadEgressRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	exec(t, st, addEgressRow, "subs", 3600)
	exec(t, st, `INSERT INTO addon_egress_files (name, at) VALUES ('a.jsonl', 1)`)
	for _, c := range []schemaCase{
		{"a time that starts no hour", `UPDATE addon_egress_log SET hour = 3601`, nil, "addon_egress_log_hour_check"},
		{"no host", `UPDATE addon_egress_log SET host = ''`, nil, "addon_egress_log_host_check"},
		{"a port below 0", `UPDATE addon_egress_log SET port = -1`, nil, "addon_egress_log_port_check"},
		{"a port over 65535", `UPDATE addon_egress_log SET port = 65536`, nil, "addon_egress_log_port_check"},
		{"another way out", `UPDATE addon_egress_log SET kind = 'dns'`, nil, "addon_egress_log_kind_check"},
		{"no result", `UPDATE addon_egress_log SET result = ''`, nil, "addon_egress_log_result_check"},
		{"fewer than no connections", `UPDATE addon_egress_log SET conns = -1`, nil, "addon_egress_log_conns_check"},
		{"fewer than no bytes up", `UPDATE addon_egress_log SET up = -1`, nil, "addon_egress_log_up_check"},
		{"fewer than no bytes down", `UPDATE addon_egress_log SET down = -1`, nil, "addon_egress_log_down_check"},
		{"fewer than no secrets", `UPDATE addon_egress_log SET with_secret = -1`, nil, "addon_egress_log_with_secret_check"},
		{"a second row of a key", addEgressRow, []any{"subs", 3600}, "addon_egress_log_pkey"},
		{"a row of no installation", addEgressRow, []any{"none", 3600}, "addon_egress_log_iid_fkey"},
		{"a file twice", `INSERT INTO addon_egress_files (name, at) VALUES ('a.jsonl', 2)`, nil, "addon_egress_files_pkey"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
}

// The ways out are the contract's, no more and no fewer. The results are not listed: the table takes a
// code a release adds. The row of an installation takes its journal with it.
func TestSchemaTakesWhatTheEgressContractHas(t *testing.T) {
	st := openStore(t)
	kinds := checkValues(t, st, "addon_egress_log_kind_check")
	if want := []string{egress.JournalProxy, egress.JournalFetch}; !slices.Equal(kinds, want) {
		t.Errorf("the kinds are %q, want %q", kinds, want)
	}
	addInstall(t, st, "subs", 3)
	exec(t, st, addEgressRow, "subs", 0)
	exec(t, st, `UPDATE addon_egress_log SET port = 0, host = 'other', result = 'a_code_to_come', conns = $1, up = $1, down = $1, with_secret = $1`, int64(1)<<50)
	exec(t, st, `DELETE FROM addon_installs`)
	if n := countRows(t, st, `SELECT count(*) FROM addon_egress_log`); n != 0 {
		t.Errorf("%d rows outlive their installation", n)
	}
}
