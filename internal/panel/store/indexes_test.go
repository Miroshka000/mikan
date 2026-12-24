package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"mikan/internal/panel/store/db"
)

// The tables keyed by (user_id, time) are read and pruned by time alone: the primary key
// cannot serve that, nor a cascade by the second column of a key. With sequential scans
// disabled, PostgreSQL must have a usable index even for a fresh empty fixture (where a
// sequential scan is usually cheaper).
func TestTimeQueriesUseTheirIndex(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET enable_seqscan=off"); err != nil {
		t.Fatal(err)
	}
	const (
		egressHours     = "SELECT l.iid IS NOT NULL, h.rows, h.failed FROM (SELECT unnest(ARRAY['a']) AS iid, unnest(ARRAY[0::BIGINT]) AS hour, unnest(ARRAY['h']) AS host, unnest(ARRAY[443]) AS port, unnest(ARRAY['ok']) AS result, generate_subscripts(ARRAY['a'], 1) AS nth) AS t LEFT JOIN addon_egress_log l ON l.iid = t.iid AND l.hour = t.hour AND l.host = t.host AND l.port = t.port AND l.kind = 'proxy' AND l.result = t.result LEFT JOIN (SELECT c.iid, c.hour, count(*) AS rows, count(*) FILTER (WHERE c.result <> 'ok') AS failed FROM (SELECT DISTINCT unnest(ARRAY['a']) AS iid, unnest(ARRAY[0::BIGINT]) AS hour) AS p JOIN addon_egress_log c ON c.iid = p.iid AND c.hour = p.hour GROUP BY c.iid, c.hour) AS h ON h.iid = t.iid AND h.hour = t.hour ORDER BY t.nth"
		removedKV       = "DELETE FROM addon_kv WHERE (addon_id, key) IN (SELECT k.addon_id, k.key FROM addon_installs i JOIN addon_kv k ON k.addon_id = i.iid WHERE i.removed_at <= 1 LIMIT 1000 FOR SHARE OF i SKIP LOCKED)"
		unusedManifests = "DELETE FROM addon_manifests WHERE sha256 IN (SELECT m.sha256 FROM addon_manifests m WHERE m.publisher_fp = '' AND NOT EXISTS (SELECT 1 FROM addon_installs i WHERE i.manifest_sha256 = m.sha256) AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.manifest_sha256 = m.sha256) LIMIT 1000 FOR UPDATE SKIP LOCKED)"
		unnamedUIFiles  = "DELETE FROM addon_ui_files WHERE (iid, bundle, path) IN (SELECT f.iid, f.bundle, f.path FROM addon_installs i JOIN addon_ui_bundles b ON b.iid = i.iid JOIN addon_ui_files f ON f.iid = b.iid AND f.bundle = b.bundle WHERE NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.iid = b.iid AND g.ui_bundle = b.bundle) LIMIT 1000 FOR SHARE OF i SKIP LOCKED)"
		eventSubjects   = "SELECT u.id FROM users u WHERE u.id = ANY(ARRAY(SELECT unnest(ARRAY[1]::BIGINT[]) UNION SELECT a.user_id FROM tg_links a WHERE a.tg_id = ANY(ARRAY[1]::BIGINT[]))) ORDER BY u.id"
		prunedEvents    = "WITH pruned AS (DELETE FROM addon_events WHERE created_at < 1 RETURNING id), marked AS (UPDATE addon_feed_state SET pruned_upto = GREATEST(pruned_upto, (SELECT max(id) FROM pruned)) WHERE EXISTS (SELECT 1 FROM pruned)) SELECT count(*) FROM pruned"
		emptyUIBundles  = "DELETE FROM addon_ui_bundles WHERE (iid, bundle) IN (SELECT b.iid, b.bundle FROM addon_installs i JOIN addon_ui_bundles b ON b.iid = i.iid WHERE NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.iid = b.iid AND g.ui_bundle = b.bundle) AND NOT EXISTS (SELECT 1 FROM addon_ui_files f WHERE f.iid = b.iid AND f.bundle = b.bundle) LIMIT 1000 FOR SHARE OF i SKIP LOCKED)"
		secretManifests = "SELECT s.iid, s.names, m.sha256, m.body FROM (SELECT x.iid, array_agg(x.name) AS names FROM addon_secrets x JOIN addon_installs c ON c.iid = x.iid AND (c.state = 'removed' OR c.updated_at <= 1) WHERE x.iid > '' AND x.set_at <= 1 GROUP BY x.iid ORDER BY x.iid LIMIT 50) AS s LEFT JOIN LATERAL (SELECT i.manifest_sha256 AS sha256 FROM addon_installs i WHERE i.iid = s.iid AND i.state <> 'removed' UNION SELECT g.manifest_sha256 FROM addon_grants_v3 g WHERE g.iid = s.iid) AS d ON TRUE LEFT JOIN addon_manifests m ON m.sha256 = d.sha256 ORDER BY s.iid"
		controlDue      = "SELECT i.iid FROM addon_runtime r JOIN addon_installs i ON i.iid = r.iid JOIN addon_grants_v3 g ON g.iid = i.iid AND g.slot = 'current' WHERE r.iid = ANY(ARRAY['subs']) AND i.protocol = 3 AND (g.rev > r.grant_rev_seen OR r.settings_rev_due > 0 OR r.migrate_from <> i.version AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 n WHERE n.iid = i.iid AND n.slot = 'next' AND n.state = 'active'))"
		addonsWanted    = "SELECT i.iid, i.ref, i.tier, i.source_kind, i.state, COALESCE(r.host_stop_seen, '')::TEXT, g.slot, g.rev, g.state, g.digest, g.manifest_sha256, m.version, (g.permissions -> 'bot:holder' IS NOT NULL)::BOOLEAN FROM addon_installs i LEFT JOIN addon_runtime r ON r.iid = i.iid LEFT JOIN addon_grants_v3 g ON g.iid = i.iid LEFT JOIN addon_manifests m ON m.sha256 = g.manifest_sha256 WHERE i.protocol = 3 ORDER BY i.iid, g.slot"
		egressGrants    = "SELECT i.iid, i.tier, i.egress_mib_per_day, g.slot, g.state, g.digest, g.manifest_sha256, g.approved_epoch, g.dev_until, COALESCE(s.values::TEXT, '{}')::TEXT, (CASE WHEN m.sha256 = ANY(ARRAY['a']) THEN ''::BYTEA ELSE m.body END)::BYTEA FROM addon_installs i JOIN addon_grants_v3 g ON g.iid = i.iid JOIN addon_manifests m ON m.sha256 = g.manifest_sha256 LEFT JOIN addon_settings_v3 s ON s.iid = i.iid WHERE i.iid = ANY(ARRAY['a']) AND i.protocol = 3 AND i.state IN ('installing', 'running', 'pending_consent') ORDER BY i.iid, g.slot"
		paymentAdapters = "SELECT i.iid, i.state, g.slot, g.state, g.digest, g.manifest_sha256, g.approved_epoch, g.dev_until, g.payment_provider, COALESCE(s.enabled, false), COALESCE(s.values::TEXT, '{}')::TEXT, (CASE WHEN m.sha256 = ANY(ARRAY['a']) THEN ''::BYTEA ELSE m.body END)::BYTEA FROM addon_installs i JOIN addon_grants_v3 g ON g.iid = i.iid JOIN addon_manifests m ON m.sha256 = g.manifest_sha256 LEFT JOIN addon_settings_v3 s ON s.iid = i.iid WHERE i.protocol = 3 AND i.source_kind = 'catalog' AND i.state <> 'removed' AND EXISTS (SELECT 1 FROM addon_grants_v3 p WHERE p.iid = i.iid AND p.payment_provider) ORDER BY i.iid, g.slot"
	)
	for _, c := range []struct{ sql, table, index string }{
		{"DELETE FROM traffic_hourly WHERE hour < 1", "traffic_hourly", "traffic_hourly_hour"},
		{"DELETE FROM traffic_daily WHERE day < 1", "traffic_daily", "traffic_daily_day"},
		{"SELECT hour, sum(up), sum(down) FROM traffic_hourly WHERE hour >= 1 GROUP BY hour ORDER BY hour", "traffic_hourly", "traffic_hourly_hour"},
		{"SELECT day, sum(up), sum(down) FROM traffic_daily WHERE day >= 1 GROUP BY day ORDER BY day", "traffic_daily", "traffic_daily_day"},
		{"SELECT u.id, sum(d.up + d.down) AS b FROM traffic_daily d JOIN users u ON u.id = d.user_id WHERE d.day >= 1 GROUP BY u.id ORDER BY b DESC LIMIT 5", "traffic_daily", "traffic_daily_day"},
		{"DELETE FROM devices WHERE last_seen < 1", "devices", "devices_last_seen"},
		{"DELETE FROM audit_log WHERE ts < 1", "audit_log", "audit_log_ts"},
		// Migration 0002.
		{"SELECT count(*) FROM payments WHERE tg_id = 1 AND status IN ('pending', 'paid') AND created_at > 1", "payments", "payments_tg"},
		{"SELECT * FROM payments WHERE tg_id = 1 AND tariff_id = 1 AND provider = 'stars' AND kind = 'new' AND user_id IS NOT DISTINCT FROM NULLIF(CAST(0 AS BIGINT), 0) AND status = 'pending' AND pay_url <> '' AND created_at > 1 ORDER BY id DESC LIMIT 1", "payments", "payments_tg"},
		{"SELECT * FROM inbound_reach WHERE at >= 1", "inbound_reach", "inbound_reach_at"},
		{"DELETE FROM inbound_reach WHERE inbound_id = 1", "inbound_reach", "inbound_reach_inbound"},
		{"DELETE FROM sub_fetches WHERE fetched_at < 1", "sub_fetches", "sub_fetches_fetched"},
		{"DELETE FROM inbound_events WHERE created_at < 1", "inbound_events", "inbound_events_created"},
		{"DELETE FROM tg_notices n WHERE n.sent_at < 1 AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = n.user_id AND n.kind IN ('traffic_90', 'traffic_100') AND u.period_start = n.period)", "tg_notices", "tg_notices_sent"},
		// The rounds of notices, every ten minutes: the terms by their end, the traffic by id.
		{"SELECT u.id FROM users u WHERE (u.expires_at, u.id) > (1, 1) AND u.expires_at <= 9 AND u.status <> 'disabled' AND NOT EXISTS (SELECT 1 FROM tg_notices n WHERE n.user_id = u.id AND n.kind = 'expired' AND n.period = u.expires_at) ORDER BY u.expires_at, u.id LIMIT 500", "users", "users_expires"},
		{"DELETE FROM user_pools WHERE pool_id = 1", "user_pools", "user_pools_pool"},
		{"DELETE FROM tariff_pools WHERE pool_id = 1", "tariff_pools", "tariff_pools_pool"},
		{"SELECT id FROM slots WHERE state = 'free' ORDER BY id LIMIT 1", "slots", "slots_free"},
		{"SELECT user_id, sum(remaining) FROM traffic_grants WHERE remaining > 0 GROUP BY user_id", "traffic_grants", "traffic_grants_spendable"},
		// Migration 0097: the housekeeping's rounds of ten minutes.
		{"DELETE FROM device_bans WHERE until IS NOT NULL AND until <= 1", "device_bans", "device_bans_until"},
		{"DELETE FROM payment_access_traffic WHERE expired_at < 1", "payment_access_traffic", "payment_access_traffic_expired"},
		{"SELECT user_id, expired_at, bytes FROM payment_access_traffic WHERE expired_at >= 1", "payment_access_traffic", "payment_access_traffic_expired"},
		// Migration 0098: a section's deletion lets its servers go (the foreign key's SET NULL).
		{"UPDATE inbound_hosts SET section_id = NULL WHERE section_id = 1", "inbound_hosts", "inbound_hosts_section"},
		{"SELECT count(*) FROM inbound_hosts WHERE section_id = 1", "inbound_hosts", "inbound_hosts_section"},
		// The first day of the sites kept (UserSitesSince), on the filters' page.
		{"SELECT coalesce(min(day), 0)::bigint AS since FROM user_sites", "user_sites", "user_sites_day"},
		// Migration 0105: the sweep of addons v3 (v3store.Sweep), a batch at a time. The
		// interactions' index leads with iid: PostgreSQL 18 skips over the few installations.
		{"DELETE FROM addon_idempotency WHERE expires_at <= 1 AND (iid, key) IN (SELECT d.iid, d.key FROM addon_idempotency d WHERE d.expires_at <= 1 LIMIT 1000)", "addon_idempotency", "addon_idempotency_expires"},
		{"SELECT COALESCE(sum(octet_length(body)), 0) FROM addon_idempotency WHERE iid = 'a'", "addon_idempotency", "addon_idempotency_pkey"},
		{"SELECT * FROM audit_log WHERE addon_iid = 'a' AND id < 100 ORDER BY id DESC LIMIT 50", "audit_log", "audit_log_addon"},
		{"DELETE FROM addon_budget_use WHERE window_start <= 1 AND (iid, scope, budget, window_start) IN (SELECT u.iid, u.scope, u.budget, u.window_start FROM addon_budget_use u WHERE u.window_start <= 1 LIMIT 1000)", "addon_budget_use", "addon_budget_use_window"},
		{"DELETE FROM addon_tokens WHERE expires_at <= 1 AND hash IN (SELECT t.hash FROM addon_tokens t WHERE t.expires_at <= 1 LIMIT 1000)", "addon_tokens", "addon_tokens_expires"},
		{"DELETE FROM addon_interactions WHERE expires_at <= 1 AND hash IN (SELECT i.hash FROM addon_interactions i WHERE i.expires_at <= 1 LIMIT 1000)", "addon_interactions", "addon_interactions_iid"},
		{"DELETE FROM addon_object_access WHERE expires_at <= 1 AND (iid, kind, object_id, source) IN (SELECT a.iid, a.kind, a.object_id, a.source FROM addon_object_access a WHERE a.expires_at IS NOT NULL AND a.expires_at <= 1 LIMIT 1000)", "addon_object_access", "addon_object_access_expires"},
		// What addons sent out: the spool taken in every five seconds, which looks its hours up and holds
		// their installations, the budgets the policy of the proxy carries, and the sweep.
		{egressHours, "addon_egress_log", "addon_egress_log_pkey"},
		{"SELECT iid FROM addon_installs WHERE iid = ANY(ARRAY['a', 'b']) ORDER BY iid FOR KEY SHARE", "addon_installs", "addon_installs_pkey"},
		{"SELECT iid, scope, used FROM addon_budget_use WHERE iid = ANY(ARRAY['a', 'b']) AND scope = ANY(ARRAY['egress', 'net/fetch']) AND budget = 'egress_mib_per_day' AND window_start = 1", "addon_budget_use", "addon_budget_use_pkey"},
		{"DELETE FROM addon_egress_log WHERE hour < 1 AND (iid, hour, host, port, kind, result) IN (SELECT l.iid, l.hour, l.host, l.port, l.kind, l.result FROM addon_egress_log l WHERE l.hour < 1 LIMIT 1000)", "addon_egress_log", "addon_egress_log_hour"},
		{"DELETE FROM addon_bot_use WHERE hour < 1 AND (iid, hour, kind) IN (SELECT b.iid, b.hour, b.kind FROM addon_bot_use b WHERE b.hour < 1 LIMIT 1000)", "addon_bot_use", "addon_bot_use_hour"},
		{"DELETE FROM addon_activity WHERE hour < 1 AND (iid, hour, kind, what, detail) IN (SELECT a.iid, a.hour, a.kind, a.what, a.detail FROM addon_activity a WHERE a.hour < 1 LIMIT 1000)", "addon_activity", "addon_activity_hour"},
		// What an installation did in up to thirty days, for its admin: a range of its own rows.
		{"SELECT what, detail, sum(calls), count(*) OVER () FROM addon_activity WHERE iid = 'a' AND hour >= 1 AND kind = 'refused' GROUP BY what, detail ORDER BY 3 DESC LIMIT 200", "addon_activity", "addon_activity_pkey"},
		{"SELECT kind, sum(n) FROM addon_bot_use WHERE iid = 'a' AND hour >= 1 GROUP BY kind", "addon_bot_use", "addon_bot_use_pkey"},
		{"SELECT host, port, sum(up), count(*) OVER () FROM addon_egress_log WHERE iid = 'a' AND hour >= 1 GROUP BY host, port ORDER BY sum(up) DESC LIMIT 200", "addon_egress_log", "addon_egress_log_pkey"},
		{"SELECT scope, budget, window_start, used FROM addon_budget_use WHERE iid = 'a' AND window_start = ANY(ARRAY[0, 3600])", "addon_budget_use", "addon_budget_use_pkey"},
		{"DELETE FROM addon_egress_files WHERE at < 1 AND name IN (SELECT f.name FROM addon_egress_files f WHERE f.at < 1 LIMIT 1000)", "addon_egress_files", "addon_egress_files_at"},
		// The same sweep takes what a removed installation keeps 30 days, then the unsigned
		// manifests nothing refers to, which their partial index lists apart from the signed
		// ones the table keeps for good: each anti-join goes by the index of its foreign key.
		{removedKV, "addon_installs", "addon_installs_removed"},
		{removedKV, "addon_kv", "addon_kv_pkey"},
		{"DELETE FROM addon_kv WHERE expires_at <= 1 AND (addon_id, key) IN (SELECT k.addon_id, k.key FROM addon_kv k WHERE k.expires_at IS NOT NULL AND k.expires_at <= 1 LIMIT 1000 FOR UPDATE SKIP LOCKED)", "addon_kv", "addon_kv_expires"},
		{"DELETE FROM addon_installs WHERE removed_at <= 1 AND iid IN (SELECT i.iid FROM addon_installs i WHERE i.removed_at <= 1 AND NOT EXISTS (SELECT 1 FROM addon_kv k WHERE k.addon_id = i.iid) LIMIT 1000 FOR UPDATE SKIP LOCKED)", "addon_installs", "addon_installs_removed"},
		{unusedManifests, "addon_manifests", "addon_manifests_unsigned"},
		{unusedManifests, "addon_installs", "addon_installs_manifest"},
		{unusedManifests, "addon_grants_v3", "addon_grants_v3_manifest"},
		// The bundles of the pages no slot of a grant names, their files first: each anti-join and
		// join goes by a key. The sweep of the files on disk asks the index which names it holds.
		{unnamedUIFiles, "addon_grants_v3", "addon_grants_v3_pkey"},
		{unnamedUIFiles, "addon_ui_files", "addon_ui_files_pkey"},
		{emptyUIBundles, "addon_grants_v3", "addon_grants_v3_pkey"},
		{emptyUIBundles, "addon_ui_files", "addon_ui_files_pkey"},
		{"SELECT DISTINCT blob FROM addon_ui_files WHERE blob = ANY(ARRAY['0'])", "addon_ui_files", "addon_ui_files_blob"},
		// The epochs the host of addons v3 reports, after every change of what it runs.
		{"UPDATE addon_grants_v3 n SET approved_epoch = h.epoch - 1 FROM (SELECT unnest(ARRAY['a']) AS iid, unnest(ARRAY[1::BIGINT]) AS epoch) AS h JOIN addon_grants_v3 c ON c.iid = h.iid AND c.slot = 'current' WHERE n.iid = h.iid AND n.slot = 'next' AND n.digest = c.digest AND n.approved_epoch > h.epoch", "addon_grants_v3", "addon_grants_v3_pkey"},
		// What the host of addons v3 is to run, every ten minutes and after a change: all the
		// installations, and by keys what each has, as the signed manifests are kept for good.
		{addonsWanted, "addon_grants_v3", "addon_grants_v3_pkey"},
		{addonsWanted, "addon_manifests", "addon_manifests_pkey"},
		{addonsWanted, "addon_runtime", "addon_runtime_pkey"},
		// The policy of egress, made every few seconds (egresspolicy.Keeper).
		{egressGrants, "addon_grants_v3", "addon_grants_v3_pkey"},
		{egressGrants, "addon_manifests", "addon_manifests_pkey"},
		// The secrets no manifest declares: a page of installations by the key of the secrets, their
		// manifests by keys too, as the signed ones are kept for good. As the panel starts, it
		// counts the secrets of other master keys without reading its own.
		{secretManifests, "addon_secrets", "addon_secrets_pkey"},
		{secretManifests, "addon_grants_v3", "addon_grants_v3_pkey"},
		// The pictures the panel sent: by the id a call names, and as their subscription goes.
		{"SELECT 1 FROM addon_panel_media WHERE file_sha256 = 'a'", "addon_panel_media", "addon_panel_media_file"},
		{"DELETE FROM addon_panel_media WHERE user_id = 1", "addon_panel_media", "addon_panel_media_user"},
		// The updates of the bot's holder, those nobody holds, and the sweep of the messages.
		{"SELECT update_id FROM addon_updates WHERE holder_iid = 'a' AND update_id >= 1 ORDER BY update_id LIMIT 100", "addon_updates", "addon_updates_holder"},
		{"SELECT count(*) FROM addon_updates WHERE holder_iid IS NULL", "addon_updates", "addon_updates_holder"},
		{"DELETE FROM addon_bot_messages WHERE kind = 'incoming' AND at <= 1", "addon_bot_messages", "addon_bot_messages_at"},
		{"DELETE FROM tg_link_uses WHERE until < 1", "tg_link_uses", "tg_link_uses_until"},
		{"SELECT 1 FROM addon_panel_media_sent WHERE chat_id = 1", "addon_panel_media_sent", "addon_panel_media_sent_chat"},
		{"DELETE FROM addon_panel_media_sent WHERE user_id = 1", "addon_panel_media_sent", "addon_panel_media_sent_user"},
		// The questions of the panel to the subscribers: their sweep, and the end of what an
		// installation asked.
		{"DELETE FROM addon_questions WHERE expires_at <= 1", "addon_questions", "addon_questions_expires"},
		{"DELETE FROM addon_questions WHERE iid = 'a'", "addon_questions", "addon_questions_iid"},
		{"SELECT 1 FROM addon_questions WHERE kind = 'balance_invoice' AND chat_id = 1", "addon_questions", "addon_questions_balance"},
		{"DELETE FROM addon_refusals WHERE until <= 1", "addon_refusals", "addon_refusals_until"},
		// Whether a picture of a transfer is of another top-up, a rejected one among them.
		{"SELECT 1 FROM topups WHERE photo_unique_id <> '' AND photo_unique_id = 'a' AND (tg_id <> 1 OR status IN ('pending', 'approved'))", "topups", "topups_photo"},
		{secretManifests, "addon_manifests", "addon_manifests_pkey"},
		// The alerts of addons: those that wait for the admin's channels, the count of the unread, and an
		// installation's own, which each new one trims.
		{"UPDATE addon_alerts SET waiting = FALSE WHERE waiting AND NOT iid = ANY(ARRAY['a'])", "addon_alerts", "addon_alerts_waiting"},
		{"SELECT iid, count(*) FROM addon_alerts WHERE seen_at IS NULL GROUP BY iid ORDER BY iid", "addon_alerts", "addon_alerts_unread"},
		{"SELECT id FROM addon_alerts WHERE iid = 'a' ORDER BY id DESC OFFSET 199 LIMIT 1", "addon_alerts", "addon_alerts_iid"},
		{"SELECT iid, count(*) FROM addon_secrets WHERE key_id < 'a' OR key_id > 'a' GROUP BY iid ORDER BY iid", "addon_secrets", "addon_secrets_key_id"},
		// The payment methods, read for every buyer who is shown them (v3pay): the installations are
		// few, and what each has goes by keys. So do its secrets.
		{paymentAdapters, "addon_grants_v3", "addon_grants_v3_pkey"},
		{paymentAdapters, "addon_manifests", "addon_manifests_pkey"},
		{paymentAdapters, "addon_settings_v3", "addon_settings_v3_pkey"},
		{"SELECT iid, name, key_id, nonce, ciphertext, set_at FROM addon_secrets WHERE iid = ANY(ARRAY['a', 'b'])", "addon_secrets", "addon_secrets_pkey"},
		// The feed of events: the round that prunes it (feed.Prune), the deliveries each event takes
		// along by its foreign key, and where the looks of the events lane find its end.
		{prunedEvents, "addon_events", "addon_events_created"},
		{"DELETE FROM addon_events WHERE iid = 'a'", "addon_events", "addon_events_iid"},
		{"DELETE FROM addon_event_deliveries WHERE event_id = 1", "addon_event_deliveries", "addon_event_deliveries_event"},
		{"SELECT max(id) FROM addon_events", "addon_events", "addon_events_pkey"},
		// Whom an event is about, read with every event written (feed.SubjectOf).
		{eventSubjects, "users", "users_pkey"},
		{eventSubjects, "tg_links", "tg_links_tg"},
		// The housekeeping's round of the developer modes over finds their grants by dev_until,
		// which few grants have (v3store.Grants.ExpireDevModes).
		{"SELECT i.iid FROM addon_installs i WHERE i.iid IN (SELECT g.iid FROM addon_grants_v3 g WHERE g.dev_until IS NOT NULL AND (g.approved_by = NULL OR g.dev_until <= 1)) ORDER BY i.iid FOR UPDATE", "addon_grants_v3", "addon_grants_v3_dev_until"},
		{"UPDATE addon_grants_v3 g SET state = 'suspended', suspend_reason = 'dev_mode', suspended_at = 1 WHERE g.dev_until IS NOT NULL AND (g.approved_by = NULL OR g.dev_until <= 1) AND g.state = 'active'", "addon_grants_v3", "addon_grants_v3_dev_until"},
		// A page of the addons' store reads the keys of its prefix alone: the range is the index's.
		{"SELECT key FROM addon_kv WHERE addon_id = 'a' AND key >= 'zzz' AND key < 'zzz' || '{' AND key > '' ORDER BY key LIMIT 1", "addon_kv", "addon_kv_pkey"},
		// The move of v1 and v2 to v3: a page of the KV searched for the panel's credentials, and what
		// refers to a run, to a key of the API and to an admin as one of those goes.
		{"SELECT key, value, version FROM addon_kv WHERE addon_id = 'a' AND key > 'k' ORDER BY key LIMIT 100", "addon_kv", "addon_kv_pkey"},
		{"SELECT 1 FROM addon_migrations WHERE run_id = 'a'", "addon_migrations", "addon_migrations_run"},
		{"UPDATE addon_found_credentials SET api_key_id = NULL WHERE api_key_id = 1", "addon_found_credentials", "addon_found_credentials_key"},
		{"UPDATE addon_found_credentials SET decided_by = NULL WHERE decided_by = 1", "addon_found_credentials", "addon_found_credentials_admin"},
		// The journal without the lines of addons, however many of those lie between.
		{"SELECT * FROM audit_log WHERE id < 9 AND COALESCE(strpos(details, '\"actor\":\"addon:'), 0) = 0 ORDER BY id DESC LIMIT 5", "audit_log", "audit_log_not_addons"},
		// What the addons that poll the control lane are to be told, looked for every 5 seconds.
		{controlDue, "addon_runtime", "addon_runtime_pkey"},
		{controlDue, "addon_grants_v3", "addon_grants_v3_pkey"},
		// The oldest event past the cursor of each installation of a list, for its health.
		{"SELECT u.created_at FROM addon_event_cursors c LEFT JOIN LATERAL (SELECT e.created_at FROM addon_events e WHERE e.id > c.acked_id ORDER BY e.id LIMIT 1) u ON true WHERE c.iid = ANY(ARRAY['subs'])", "addon_events", "addon_events_pkey"},
	} {
		rows, err := conn.QueryContext(ctx, "EXPLAIN "+c.sql)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		var plan []string
		for rows.Next() {
			var detail string
			if err := rows.Scan(&detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		text := strings.Join(plan, "; ")
		if !strings.Contains(text, c.index) {
			t.Errorf("%s\n  plan: %s\n  want a search by %s", c.sql, text, c.index)
		}
		if strings.Contains(text, "SCAN "+c.table) && !strings.Contains(text, c.index) {
			t.Errorf("%s scans %s: %s", c.sql, c.table, text)
		}
	}
}

// A device's visit (TouchBoundDevice, on the subscription's every fetch) changes no column an
// index holds, so PostgreSQL updates the row in place (HOT) and writes none of the table's
// indexes. An index on last_seen would make every visit write them all; the housekeeping
// chooses the idle devices outside its transaction instead (Devices.ForgetIdle).
func TestTouchingADeviceWritesNoIndex(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []string{
		"INSERT INTO users(id,name,sub_token,period_start,created_at,updated_at) VALUES(41,'u','tok',1,1,1)",
		"INSERT INTO slots(id,name,uuid,secret,state,created_at) VALUES(7,'s','uuid','x','assigned',1)",
		"INSERT INTO bound_devices(id,user_id,hwid,slot_id,created_at,last_seen) VALUES(3,41,'phone-0123456789',7,1,1)",
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // done by the test, or rolled back here
	if err := st.Q.WithTx(tx).TouchBoundDevice(ctx, db.TouchBoundDeviceParams{Os: "Android", OsVersion: "15", Model: "Pixel", App: "happ", LastIp: "203.0.113.5", LastSeen: 1_800_000_000, ID: 3}); err != nil {
		t.Fatal(err)
	}
	var hot int64
	if err := tx.QueryRowContext(ctx, "SELECT pg_stat_get_xact_tuples_hot_updated('bound_devices'::regclass)").Scan(&hot); err != nil {
		t.Fatal(err)
	}
	if hot != 1 {
		t.Fatalf("%d HOT updates of the visit, want 1: an index holds a column it writes", hot)
	}
}

// FindOpenPayment's user 0 is an invoice without a user (NULL), never somebody else's.
func TestFindOpenPaymentUserZero(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []string{
		"INSERT INTO tariffs(id,name,duration_days,created_at) VALUES(5,'t',30,1)",
		"INSERT INTO users(id,name,sub_token,period_start,created_at,updated_at) VALUES(41,'u','tok',1,1,1)",
		"INSERT INTO payments(id,provider,payload,tg_id,kind,user_id,tariff_id,tariff_name,amount,currency,status,pay_url,created_at) VALUES(1,'stars','p1',7,'new',NULL,5,'t',1,'XTR','pending','u',10),(2,'stars','p2',7,'renew',41,5,'t',1,'XTR','pending','u',10)",
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	find := func(kind string, user int64) int64 {
		p, err := st.Q.FindOpenPayment(ctx, db.FindOpenPaymentParams{TgID: 7, TariffID: sql.NullInt64{Int64: 5, Valid: true}, Provider: "stars", Kind: kind, UserID: user, Since: 1})
		if errors.Is(err, sql.ErrNoRows) {
			return 0
		} else if err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	if find("new", 0) != 1 || find("renew", 41) != 2 || find("renew", 0) != 0 || find("new", 41) != 0 {
		t.Fatal("FindOpenPayment matched the wrong user")
	}
}
