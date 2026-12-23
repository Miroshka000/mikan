package v3store

import (
	"context"
	"strings"
	"testing"
)

// goesWithRemoval are the tables a removal empties at once (§9.4, DeleteAddonInstallData), each with a
// row of the installation $1 for TestRemove, "" where its world has one already.
var goesWithRemoval = map[string]string{
	"addon_grants_v3":    "",
	"addon_tokens":       "",
	"addon_interactions": "",
	"addon_idempotency": `INSERT INTO addon_idempotency (iid, key, request_sha256, status, body, created_at, expires_at)
		VALUES ($1, 'k', repeat('a', 64), 200, '', 1, 2)`,
	"addon_budget_use":    `INSERT INTO addon_budget_use (iid, scope, budget, window_start, used) VALUES ($1, 'users:write', 'changes_per_day', 1, 1)`,
	"addon_contacts":      `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, 42, 1, 1)`,
	"addon_object_access": `INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES ($1, 'user', '7', 'own', NULL)`,
	"addon_runtime":       `INSERT INTO addon_runtime (iid) VALUES ($1)`,
	"addon_secrets": `INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, set_at)
		VALUES ($1, 'api_key', repeat('0', 16), decode(repeat('00', 12), 'hex'), decode(repeat('00', 17), 'hex'), 1)`,
	"addon_event_cursors": `INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, updated_at) VALUES ($1, 0, 0, 0, 1)`,
	"addon_events":        `INSERT INTO addon_events (type, data, created_at, iid) VALUES ('account.transfer.declined', '{}', 1, $1)`,
	"addon_event_deliveries": `WITH e AS (INSERT INTO addon_events (type, data, created_at, iid) VALUES ('node.up', '{}', 1, $1) RETURNING id)
		INSERT INTO addon_event_deliveries (iid, event_id, scope, at) SELECT $1, id, 'events.nodes:read', 1 FROM e`,
	"addon_grant_requests": `INSERT INTO addon_grant_requests (iid, scope, requested_at) VALUES ($1, 'users:write', 1)`,
	"addon_settings_v3": `INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, enabled, updated_at)
		VALUES ($1, 1, '{}', 1, 'ok', true, 1)`,
	"addon_updates":      `INSERT INTO addon_updates (update_id, body, created_at, holder_iid, tg_id, kind) VALUES (1, '{}', 1, $1, 42, 'message')`,
	"addon_bot_messages": `INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, at) VALUES ($1, 42, 1, 'own', 1)`,
	"addon_questions": `WITH u AS (INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (7, 'a', 'a', 0, 0, 0) RETURNING id)
		INSERT INTO addon_questions (nonce_sha256, kind, iid, user_id, chat_id, created_at, expires_at) SELECT repeat('a', 64), 'unlink', $1, id, 42, 1, 2 FROM u`,
	"addon_chat_grants": `INSERT INTO addon_chat_grants (iid, chat_id, type, title, granted_at) VALUES ($1, -100, 'group', 'g', 1)`,
	"addon_alerts":      `INSERT INTO addon_alerts (iid, level, text, at, waiting) VALUES ($1, 'info', 'x', 1, TRUE)`,
}

// staysAfterRemoval are the tables whose rows a removal leaves, and why the pair that installs the
// addon again may find them.
var staysAfterRemoval = map[string]string{
	"addon_annotations":  "what it put on subscriptions waits 30 days with the KV (§9.4)",
	"addon_account_refs": "the handles of the accounts the KV names, 30 days with it (§9.4)",
	"addon_activity":     "what it read and was refused is asked after it is gone, as what it sent out is",
	"addon_bot_use":      "what it did as the bot is asked after it is gone, as what it sent out is",
	"addon_egress_log":   "what the addon sent out is asked after it is gone, 30 days (§6.9)",
	"addon_ui_bundles":   "the sweep drops a bundle no slot of a grant names",
}

// The row of a removed installation stays 30 days, so no ON DELETE CASCADE deletes what refers to it,
// and the same pair installed again gets it back (§9.4). So each table that refers to an installation
// says which of the two it is: whoever adds one adds it to goesWithRemoval, and to
// DeleteAddonInstallData, or tells here why its rows stay.
func TestInstallTablesGoOrStay(t *testing.T) {
	st := openStore(t)
	rows, err := st.DB.QueryContext(context.Background(), `SELECT DISTINCT r.relname FROM pg_constraint c JOIN pg_class r ON r.oid = c.conrelid
		WHERE c.contype = 'f' AND c.confrelid = 'addon_installs'::regclass ORDER BY r.relname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	refers := map[string]bool{}
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		refers[table] = true
		_, goes := goesWithRemoval[table]
		_, stays := staysAfterRemoval[table]
		if goes == stays {
			t.Errorf("%s refers to addon_installs: a removal empties it (goesWithRemoval: %v) or leaves it (staysAfterRemoval: %v)", table, goes, stays)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for table := range goesWithRemoval {
		if !refers[table] {
			t.Errorf("%s refers to no installation", table)
		}
	}
	for table := range staysAfterRemoval {
		if !refers[table] {
			t.Errorf("%s refers to no installation", table)
		}
	}
}

// Each constraint of 0105 on what steps 9 and 10 write refuses its bad row on its own (§16.5, §16.6).
func TestSchemaOfTheMoveRefusesBadRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	run := strings.Repeat("a", 32)
	exec(t, st, `UPDATE addon_installs SET repo_id = 812345678, owner_id = 91234567`)
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	exec(t, st, `INSERT INTO webhook_endpoints (name, url, secret, created_at, secret_at) VALUES ('crm', 'https://crm.example.com/hook', 'x', 1, 1)`)
	exec(t, st, `INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at) VALUES ($1, '0.6.0.0', 'update', 'none', 'keep', 1)`, run)
	exec(t, st, `INSERT INTO addon_migrations (iid, run_id, outcome, protocol, at) VALUES ('telegram', $1, 'pending', 2, 1)`, run)
	exec(t, st, `INSERT INTO addon_found_credentials (iid, source, kind, count, found_at) VALUES ('subs', 'kv', 'webhook_secret', 1, 1)`)
	for _, c := range []schemaCase{
		{"the repository of an addon of a source", `UPDATE addon_installs SET source_kind = 'source', source_id = $1, owner_id = NULL`,
			[]any{addSource(t, st)}, "addon_installs_repo"},
		{"the owner of an official one's", `UPDATE addon_installs SET source_kind = 'catalog', tier = 'official', ref = 'getmikan/subs', repo_id = NULL`,
			nil, "addon_installs_repo"},
		{"a repository of number 0", `UPDATE addon_installs SET repo_id = 0`, nil, "addon_installs_repo_id_check"},
		{"an owner of number 0", `UPDATE addon_installs SET owner_id = 0`, nil, "addon_installs_owner_id_check"},
		{"an approval that came about another way", `UPDATE addon_grants_v3 SET approval = 'gift'`, nil, "addon_grants_v3_approval_check"},
		{"a webhook off for a reason of no kind", `UPDATE webhook_endpoints SET disabled_reason = 'bored'`, nil, "webhook_endpoints_disabled_reason_check"},
		{"a run of another id", `UPDATE addon_migration_runs SET id = 'plan'`, nil, "addon_migration_runs_id_check"},
		{"a run for no reason", `UPDATE addon_migration_runs SET basis = ''`, nil, "addon_migration_runs_basis_check"},
		{"a run nobody confirmed that way", `UPDATE addon_migration_runs SET ack = 'phone'`, nil, "addon_migration_runs_ack_check"},
		{"a run with another holder of the bot", `UPDATE addon_migration_runs SET holder = 'telegram'`, nil, "addon_migration_runs_holder_check"},
		{"webhooks that are no list", `UPDATE addon_migration_runs SET webhooks = '{}'`, nil, "addon_migration_runs_webhooks_check"},
		{"an addon of no run", `UPDATE addon_migrations SET run_id = repeat('b', 32)`, nil, "addon_migrations_run_id_fkey"},
		{"a run gone under its addons", `DELETE FROM addon_migration_runs`, nil, "addon_migrations_run_id_fkey"},
		{"an outcome of no kind", `UPDATE addon_migrations SET outcome = 'lost'`, nil, "addon_migrations_outcome_check"},
		{"failed for no code", `UPDATE addon_migrations SET outcome = 'failed'`, nil, "addon_migrations_code"},
		{"a code of one that did not fail", `UPDATE addon_migrations SET code = 'iid_taken'`, nil, "addon_migrations_code"},
		{"an addon of protocol 3", `UPDATE addon_migrations SET protocol = 3`, nil, "addon_migrations_protocol_check"},
		{"warnings that are no list", `UPDATE addon_migrations SET warnings = '{}'`, nil, "addon_migrations_warnings_check"},
		{"fewer than no attempts", `UPDATE addon_migrations SET attempts = -1`, nil, "addon_migrations_attempts_check"},
		{"a second row of an addon", `INSERT INTO addon_migrations (iid, run_id, outcome, protocol, at) VALUES ('telegram', $1, 'pending', 2, 1)`,
			[]any{run}, "addon_migrations_pkey"},
		{"a credential found nowhere", `UPDATE addon_found_credentials SET source = 'log'`, nil, "addon_found_credentials_source_check"},
		{"a credential found no times", `UPDATE addon_found_credentials SET count = 0`, nil, "addon_found_credentials_count_check"},
		{"a decision of no kind", `UPDATE addon_found_credentials SET decision = 'later'`, nil, "addon_found_credentials_decision_check"},
		{"a second row of a kind of an addon", `INSERT INTO addon_found_credentials (iid, source, kind, count, found_at)
			VALUES ('subs', 'kv', 'webhook_secret', 1, 1)`, nil, "addon_found_credentials_iid_source_kind_key_prefix_key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
}

// What was found of a key of the API stays when the key goes, of several keys of one addon as well, and
// so does the admin's decision when he does.
func TestFoundCredentialsOutliveTheirKeys(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1), (2, 'second', 'x', 1)`)
	exec(t, st, `INSERT INTO api_keys (id, admin_id, name, prefix, hash, scope, created_at)
		VALUES (1, 1, 'bot', 'mk_aaaa', 'a', 'full', 1), (2, 1, 'crm', 'mk_bbbb', 'b', 'read', 1)`)
	exec(t, st, `INSERT INTO addon_found_credentials (iid, source, kind, key_prefix, key_name, key_scope, api_key_id, count, decision, decided_by, decided_at, found_at)
		SELECT 'subs-bot', 'kv', 'api_key', prefix, name, scope, id, 1, 'revoked', 2, 2, 1 FROM api_keys`)
	exec(t, st, `DELETE FROM api_keys WHERE id = 1`)
	exec(t, st, `DELETE FROM api_keys WHERE id = 2`)
	exec(t, st, `DELETE FROM admins WHERE id = 2`)
	if n := countRows(t, st, `SELECT count(*) FROM addon_found_credentials
		WHERE api_key_id IS NULL AND decided_by IS NULL AND decision = 'revoked' AND key_name <> ''`); n != 2 {
		t.Fatalf("%d of the 2 rows are left", n)
	}
}
