-- name: ListAddonMoveRuns :many
-- The runs of the move as the admin reads what came of them, the oldest first.
SELECT id, release, from_release, webhooks::TEXT AS webhooks, started_at, COALESCE(finished_at, 0)::BIGINT AS finished_at,
  COALESCE(dismissed_at, 0)::BIGINT AS dismissed_at
FROM addon_migration_runs ORDER BY started_at, id;

-- name: ListAddonMoveOutcomes :many
-- What became of each addon of v1 and v2, with the ref of the installation it has.
SELECT m.iid, COALESCE(i.ref, '')::TEXT AS ref, m.outcome, m.code, m.protocol, m.orphan, m.from_version, m.to_version,
  m.warnings::TEXT AS warnings, m.at
FROM addon_migrations m LEFT JOIN addon_installs i ON i.iid = m.iid
ORDER BY m.iid;

-- name: ListFoundCredentials :many
SELECT f.id, f.iid, f.source, f.kind, f.key_prefix, f.key_name, f.key_scope, f.count, f.decision, f.found_at,
  (f.api_key_id IS NOT NULL)::BOOLEAN AS live
FROM addon_found_credentials f ORDER BY f.source = 'address', f.iid, f.id;

-- name: LockFoundKeys :many
-- The rows of ids that are of keys of the API, held until the admin's decision on them is written.
-- api_key_id is 0 for a key that is deleted already.
SELECT id, COALESCE(api_key_id, 0)::BIGINT AS api_key_id, key_name FROM addon_found_credentials
WHERE id = ANY(sqlc.arg(ids)::BIGINT[]) AND kind = sqlc.arg(kind)
ORDER BY id FOR UPDATE;

-- name: DecideFoundKeys :exec
-- The admin's decision on keys, in every row there is of each.
UPDATE addon_found_credentials SET decision = sqlc.arg(decision), decided_by = sqlc.arg(decided_by), decided_at = sqlc.arg(at)::BIGINT
WHERE api_key_id = ANY(sqlc.arg(keys)::BIGINT[]);

-- name: DeleteFoundKeys :exec
DELETE FROM api_keys WHERE id = ANY(sqlc.arg(keys)::BIGINT[]);

-- name: DismissAddonMoveRuns :exec
UPDATE addon_migration_runs SET dismissed_at = sqlc.arg(at)::BIGINT WHERE finished_at IS NOT NULL;

-- name: ListStoppedAddonsOfV2 :many
-- The installations of protocols 1 and 2, all stopped for good, or the one of iid when it is given.
SELECT i.iid, i.ref, i.publisher_fp, i.tier, i.protocol, i.version, i.source_kind, i.state, i.state_reason, i.created_at, i.updated_at,
  COALESCE(s.title, '')::TEXT AS source_title
FROM addon_installs i LEFT JOIN addon_sources s ON s.id = i.source_id
WHERE i.protocol < 3 AND i.state <> 'removed' AND (sqlc.narg(iid)::TEXT IS NULL OR i.iid = sqlc.narg(iid)::TEXT)
ORDER BY i.iid;

-- name: ListFailedAddonMoves :many
-- The addons that did not go over, or the one of iid when it is given: they have no installation. Where
-- the panel had each from is as GetAddonV2Origin tells it. official: the plan has a version of v3 of it, so it
-- is one mikan builds.
SELECT m.iid, m.code, m.protocol, m.from_version, m.at, (m.to_version <> '')::BOOLEAN AS official,
  COALESCE(o.source_id, 0)::BIGINT AS source_id, COALESCE(s.url, '')::TEXT AS source_url, COALESCE(s.key, '')::TEXT AS source_key,
  COALESCE(s.title, '')::TEXT AS source_title, COALESCE(c.repo, '')::TEXT AS repo, COALESCE(c.key, '')::TEXT AS repo_key,
  COALESCE(g.version, '')::TEXT AS version
FROM addon_migrations m
LEFT JOIN addon_origins o ON o.addon_id = m.iid
LEFT JOIN addon_sources s ON s.id = o.source_id
LEFT JOIN addon_community c ON c.addon_id = m.iid
LEFT JOIN addon_grants g ON g.addon_id = m.iid
WHERE m.outcome = 'failed' AND (sqlc.narg(iid)::TEXT IS NULL OR m.iid = sqlc.narg(iid)::TEXT)
ORDER BY m.iid;

-- name: HasAddonKV :one
SELECT EXISTS (SELECT 1 FROM addon_kv WHERE addon_id = $1)::BOOLEAN AS has;

-- name: ForgetAddonV2 :exec
-- What an addon of v1 or v2 left in the panel but its KV, which stays its 30 days (§9.4): its rights, where
-- it came from, its place in the feed, the keys of its grants of days and an adapter's settings, the
-- provider's keys among them.
WITH grants AS (DELETE FROM addon_grants g WHERE g.addon_id = sqlc.arg(iid)::TEXT),
  origins AS (DELETE FROM addon_origins o WHERE o.addon_id = sqlc.arg(iid)::TEXT),
  community AS (DELETE FROM addon_community c WHERE c.addon_id = sqlc.arg(iid)::TEXT),
  cursors AS (DELETE FROM addon_cursors v WHERE v.addon_id = sqlc.arg(iid)::TEXT),
  keys AS (DELETE FROM addon_grant_keys k WHERE k.addon_id = sqlc.arg(iid)::TEXT)
DELETE FROM settings s WHERE s.key = 'addon.' || sqlc.arg(iid)::TEXT;

-- name: SetAddonMoveRemoved :exec
-- The admin removed what the move had stopped, failed at or left.
UPDATE addon_migrations SET outcome = 'removed', code = '' WHERE iid = $1;
