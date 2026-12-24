-- name: ListAddonTraces :many
-- What the addons of v1 and v2 left in the panel, by id, whose move is not settled: a grant of v2
-- (granted), an adapter's settings (configured), a namespace of the KV that is no installation's of
-- protocol 3 (stored). planned: the move has a row of it. The namespaces are found by the primary key
-- alone, one step a namespace: the KV may be of hundreds of mebibytes.
WITH RECURSIVE spaces AS (
  (SELECT k.addon_id FROM addon_kv k ORDER BY k.addon_id LIMIT 1)
  UNION ALL
  SELECT (SELECT k.addon_id FROM addon_kv k WHERE k.addon_id > s.addon_id ORDER BY k.addon_id LIMIT 1)
  FROM spaces s WHERE s.addon_id IS NOT NULL
), traces AS (
  SELECT g.addon_id AS id, TRUE AS granted, FALSE AS configured, FALSE AS stored FROM addon_grants g
  UNION ALL
  SELECT substr(s.key, length('addon.') + 1), FALSE, TRUE, FALSE FROM settings s WHERE starts_with(s.key, 'addon.')
  UNION ALL
  SELECT s.addon_id, FALSE, FALSE, TRUE FROM spaces s
  WHERE s.addon_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM addon_installs i WHERE i.iid = s.addon_id AND i.protocol = 3)
)
SELECT t.id::TEXT AS id, bool_or(t.granted)::BOOLEAN AS granted, bool_or(t.configured)::BOOLEAN AS configured,
  bool_or(t.stored)::BOOLEAN AS stored, (m.iid IS NOT NULL)::BOOLEAN AS planned
FROM traces t LEFT JOIN addon_migrations m ON m.iid = t.id
WHERE m.iid IS NULL OR m.outcome IN ('pending', 'failed')
GROUP BY t.id, m.iid ORDER BY t.id;

-- name: ListAddonMoves :many
-- Every run, the oldest first, with the addons whose rows it wrote last; one that has none of them is one
-- row without an iid. unscanned: the KV of the addon was not searched for the panel's credentials.
SELECT r.id AS run_id, r.started_at, (r.finished_at IS NOT NULL)::BOOLEAN AS finished, COALESCE(m.iid, '')::TEXT AS iid,
  COALESCE(m.outcome, '')::TEXT AS outcome, COALESCE(m.code, '')::TEXT AS code,
  (m.iid IS NOT NULL AND m.kv_scanned_at IS NULL)::BOOLEAN AS unscanned
FROM addon_migration_runs r LEFT JOIN addon_migrations m ON m.run_id = r.id
ORDER BY r.started_at, r.id, m.iid;

-- name: CountUndecidedAddonKeys :one
-- The live keys of the API the data of addons held, on which the admin has yet to decide.
SELECT count(DISTINCT api_key_id) FROM addon_found_credentials WHERE decision = 'pending';

-- name: AddAddonMoveRun :exec
INSERT INTO addon_migration_runs (id, release, from_release, basis, ack, holder, started_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (id) DO NOTHING;

-- name: PlanAddonMoves :exec
-- The addons of a run, each with the row it begins with (pending, or leftover for settings alone). What
-- is settled stays as it is, but for the settings of an adapter that a later plan brings over after all.
-- One that failed keeps its code until it is tried again.
INSERT INTO addon_migrations AS m (iid, run_id, outcome, protocol, orphan, from_version, to_version, at)
SELECT p.iid, sqlc.arg(run_id)::TEXT, p.outcome, p.protocol, p.orphan, p.from_version, p.to_version, sqlc.arg(at)::BIGINT
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(outcomes)::TEXT[]) AS outcome,
             unnest(sqlc.arg(protocols)::SMALLINT[]) AS protocol, unnest(sqlc.arg(orphans)::BOOLEAN[]) AS orphan,
             unnest(sqlc.arg(from_versions)::TEXT[]) AS from_version, unnest(sqlc.arg(to_versions)::TEXT[]) AS to_version) AS p
ON CONFLICT (iid) DO UPDATE SET run_id = EXCLUDED.run_id, protocol = EXCLUDED.protocol, orphan = EXCLUDED.orphan,
  from_version = EXCLUDED.from_version, to_version = EXCLUDED.to_version, at = EXCLUDED.at,
  outcome = CASE WHEN m.outcome = 'failed' AND EXCLUDED.outcome = 'pending' THEN 'failed' ELSE EXCLUDED.outcome END,
  code = CASE WHEN m.outcome = 'failed' AND EXCLUDED.outcome = 'pending' THEN m.code ELSE '' END
WHERE m.outcome IN ('pending', 'failed') OR (m.outcome = 'leftover' AND EXCLUDED.outcome = 'pending');

-- name: DropUnplannedAddonMoves :exec
-- What an earlier plan began and run_id does not name: nothing of it is in the panel or on the host.
DELETE FROM addon_migrations WHERE outcome IN ('pending', 'failed') AND run_id <> sqlc.arg(run_id)::TEXT;

-- name: CloseAddonMoveRuns :exec
-- The runs another plan takes over from.
UPDATE addon_migration_runs SET finished_at = sqlc.arg(at)::BIGINT WHERE finished_at IS NULL AND id <> sqlc.arg(id)::TEXT;

-- name: AdoptAddonMoveRun :execrows
-- The addons of the run are over. Once: what the plan says of the bot is done with it.
UPDATE addon_migration_runs SET adopted_at = sqlc.arg(at)::BIGINT WHERE id = $1 AND adopted_at IS NULL;

-- name: SetAddonMoveRunWebhooks :exec
UPDATE addon_migration_runs SET webhooks = sqlc.arg(webhooks)::TEXT::JSONB WHERE id = $1;

-- name: FinishAddonMoveRun :execrows
-- A row once: the admin is told of the run with it.
UPDATE addon_migration_runs SET finished_at = sqlc.arg(at)::BIGINT WHERE id = $1 AND finished_at IS NULL;

-- name: LockAddonMove :one
SELECT outcome, from_version, (kv_scanned_at IS NOT NULL)::BOOLEAN AS scanned FROM addon_migrations WHERE iid = $1 FOR UPDATE;

-- name: SettleAddonMove :exec
UPDATE addon_migrations SET outcome = $2, code = '', from_version = $3, to_version = $4, warnings = sqlc.arg(warnings)::TEXT::JSONB,
  attempts = attempts + 1, at = sqlc.arg(at)::BIGINT
WHERE iid = $1;

-- name: FailAddonMove :many
-- One try more that came to nothing. news: it is for another code than the try before. No row for an
-- addon whose move is settled.
WITH was AS (SELECT m.iid, m.code FROM addon_migrations m WHERE m.iid = sqlc.arg(iid) AND m.outcome IN ('pending', 'failed') FOR UPDATE)
UPDATE addon_migrations m SET outcome = 'failed', code = sqlc.arg(code)::TEXT, attempts = m.attempts + 1, at = sqlc.arg(at)::BIGINT
FROM was WHERE m.iid = was.iid
RETURNING (was.code <> sqlc.arg(code)::TEXT)::BOOLEAN AS news;

-- name: GetAddonV2Origin :one
-- Where the panel had the addon id of v1 or v2 from, beside the state of the host: a source (source_id not 0)
-- or the registry (repo not empty), each with its key; neither for the catalog and the admin's own.
SELECT COALESCE(o.source_id, 0)::BIGINT AS source_id, COALESCE(s.url, '')::TEXT AS source_url, COALESCE(s.key, '')::TEXT AS source_key,
  COALESCE(c.repo, '')::TEXT AS repo, COALESCE(c.key, '')::TEXT AS repo_key, COALESCE(g.version, '')::TEXT AS version
FROM (SELECT sqlc.arg(id)::TEXT AS id) AS a
LEFT JOIN addon_origins o ON o.addon_id = a.id
LEFT JOIN addon_sources s ON s.id = o.source_id
LEFT JOIN addon_community c ON c.addon_id = a.id
LEFT JOIN addon_grants g ON g.addon_id = a.id;

-- name: AddStoppedAddonInstall :exec
-- An addon of v1 or v2, stopped for good: a card for the admin and the way of its data to a version of v3
-- (§16.7).
INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, source_kind, source_id, state, state_reason,
  created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'stopped', 'protocol_removed', sqlc.arg(at), sqlc.arg(at));

-- name: MoveAddonV2Cursor :exec
-- The cursor of iid where the addon of v2 stood in the feed: past the last event it took, or, when it never
-- told, past the last one from before since, the admin's approval of its rights. The floor is the lower of
-- the two, and neither is past the end of the feed. A cursor there is none of stays so: the grant gives no
-- events.
UPDATE addon_event_cursors c SET floor_id = LEAST(n.start_id, n.acked_id), acked_id = n.acked_id, delivered_id = n.acked_id,
  earlier = '[]', lease = NULL, lease_upto = NULL, leased_at = NULL, lease_expires_at = NULL, updated_at = sqlc.arg(now)::BIGINT
FROM (
  SELECT f.start_id, LEAST(COALESCE((SELECT v.last_id FROM addon_cursors v WHERE v.addon_id = sqlc.arg(iid)::TEXT), f.start_id), f.end_id) AS acked_id
  FROM (
    SELECT e.end_id, COALESCE((SELECT min(v.id) - 1 FROM addon_events v WHERE v.created_at >= sqlc.arg(since)::BIGINT), e.end_id) AS start_id
    FROM (SELECT GREATEST((SELECT max(v.id) FROM addon_events v), (SELECT s.pruned_upto FROM addon_feed_state s), 0)::BIGINT AS end_id) e
  ) f
) n
WHERE c.iid = sqlc.arg(iid)::TEXT;

-- name: ListMovedAddonsNotStarted :many
-- The addons that went over to v3 with their grant and whose build the host never brought up: no
-- handshake was made, nobody stopped or suspended them, and the grant is the one of the move, not of an
-- installation from the catalog since. failed_* say of the last try, zero where nothing is noted.
SELECT i.iid, COALESCE(r.failed_version, '')::TEXT AS failed_version, COALESCE(r.failed_code, '')::TEXT AS failed_code,
  COALESCE(r.failed_error, '')::TEXT AS failed_error, COALESCE(r.failed_at, 0)::BIGINT AS failed_at
FROM addon_migrations m
JOIN addon_installs i ON i.iid = m.iid AND i.protocol = 3 AND i.state = 'stopped' AND i.state_reason = 'start_failed'
JOIN addon_grants_v3 g ON g.iid = m.iid AND g.slot = 'current' AND g.state = 'active' AND g.approval <> 'admin'
LEFT JOIN addon_runtime r ON r.iid = m.iid
WHERE m.outcome = 'moved' AND COALESCE(r.last_session_at, 0) = 0
ORDER BY i.iid;
