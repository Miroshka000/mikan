-- name: GetAddonGrant :one
SELECT * FROM addon_grants WHERE addon_id = $1;

-- name: UpsertAddonGrant :exec
INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (addon_id) DO UPDATE SET version = EXCLUDED.version, permissions = EXCLUDED.permissions,
  approved_by = EXCLUDED.approved_by, approved_at = EXCLUDED.approved_at;

-- name: DeleteAddonGrant :exec
DELETE FROM addon_grants WHERE addon_id = $1;

-- name: ListAddonKeys :many
SELECT key, version, expires_at FROM addon_kv
WHERE addon_id = $1 AND key >= sqlc.arg(prefix)::TEXT AND key < sqlc.arg(prefix)::TEXT || '{' AND key > sqlc.arg(after)::TEXT
  AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)
ORDER BY key LIMIT sqlc.arg(lim)::INT;

-- name: PruneAddonKV :execrows
-- One batch of the sweep (v3store.Sweep): the values past their end of addons of every protocol.
-- A row a write holds waits for the next round, so the sweep and a batch of an addon over the
-- same keys never wait for each other.
DELETE FROM addon_kv
WHERE expires_at <= sqlc.arg(now)::BIGINT AND (addon_id, key) IN (
  SELECT k.addon_id, k.key FROM addon_kv k
  WHERE k.expires_at IS NOT NULL AND k.expires_at <= sqlc.arg(now)::BIGINT
  LIMIT sqlc.arg(batch)::INT
  FOR UPDATE SKIP LOCKED);

-- name: LockAddonEvents :exec
SELECT pg_advisory_xact_lock(sqlc.arg(key)::BIGINT);

-- name: AddAddonEvent :exec
-- iid is the one installation the event is for, NULL for every reader.
INSERT INTO addon_events (type, user_id, tg_id, data, dedupe_key, created_at, subject_state, iid)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (dedupe_key) DO NOTHING;

-- name: AddAddonEvents :exec
-- Several events in one statement, in the order of the arrays, which are of one length; 0 and an
-- empty text stand for NULL.
INSERT INTO addon_events (type, user_id, tg_id, data, dedupe_key, created_at, subject_state)
SELECT t.type, NULLIF(t.user_id, 0), NULLIF(t.tg_id, 0), t.data, NULLIF(t.dedupe_key, ''), sqlc.arg(created_at)::BIGINT, NULLIF(t.subject_state, '')::JSONB
FROM (SELECT generate_series(1, cardinality(sqlc.arg(types)::TEXT[])) AS n, unnest(sqlc.arg(types)::TEXT[]) AS type,
  unnest(sqlc.arg(user_ids)::BIGINT[]) AS user_id, unnest(sqlc.arg(tg_ids)::BIGINT[]) AS tg_id, unnest(sqlc.arg(data)::TEXT[]) AS data,
  unnest(sqlc.arg(dedupe_keys)::TEXT[]) AS dedupe_key, unnest(sqlc.arg(subject_states)::TEXT[]) AS subject_state) AS t
ORDER BY t.n
ON CONFLICT (dedupe_key) DO NOTHING;

-- name: ListAddonEvents :many
-- The feed as the addons of protocol 2 and the webhooks read it: without what is for one
-- installation of protocol 3 alone.
SELECT * FROM addon_events
WHERE id > sqlc.arg(after)::BIGINT AND iid IS NULL
  AND (COALESCE(cardinality(sqlc.arg(types)::TEXT[]), 0) = 0 OR type = ANY(sqlc.arg(types)::TEXT[]))
ORDER BY id LIMIT sqlc.arg(lim)::INT;

-- name: GetAddonCursor :one
SELECT COALESCE((SELECT last_id FROM addon_cursors WHERE addon_id = $1), 0)::BIGINT AS last_id;

-- name: AckAddonEvents :exec
INSERT INTO addon_cursors (addon_id, last_id, updated_at)
VALUES ($1, LEAST(sqlc.arg(last_id)::BIGINT, (SELECT COALESCE(max(id), 0) FROM addon_events)), $2)
ON CONFLICT (addon_id) DO UPDATE SET last_id = GREATEST(addon_cursors.last_id, EXCLUDED.last_id), updated_at = EXCLUDED.updated_at;

-- name: PruneAddonEvents :one
-- Deletes the events written before that time and, in the same statement, moves the mark of how
-- far the feed is pruned: no look of an addon at the feed finds the events gone and the mark
-- where it was. It gives how many it deleted.
WITH pruned AS (DELETE FROM addon_events WHERE created_at < sqlc.arg(before)::BIGINT RETURNING id),
  marked AS (UPDATE addon_feed_state SET pruned_upto = GREATEST(pruned_upto, (SELECT max(id) FROM pruned))
    WHERE EXISTS (SELECT 1 FROM pruned))
SELECT count(*) FROM pruned;

-- name: AddAddonUpdate :exec
INSERT INTO addon_updates (update_id, body, created_at) VALUES ($1, $2, $3)
ON CONFLICT (update_id) DO NOTHING;

-- name: CountAddonUpdates :one
-- The updates kept for an addon of protocol 2, as the three after it: those an installation of
-- protocol 3 holds are its own (addons_v3_holder.sql).
SELECT count(*) FROM addon_updates WHERE holder_iid IS NULL;

-- name: ListAddonUpdates :many
SELECT update_id, body FROM addon_updates WHERE holder_iid IS NULL AND update_id >= sqlc.arg(from_id)::BIGINT
ORDER BY update_id LIMIT sqlc.arg(lim)::INT;

-- name: AckAddonUpdates :exec
DELETE FROM addon_updates WHERE holder_iid IS NULL AND update_id < sqlc.arg(below)::BIGINT;

-- name: PruneAddonUpdates :execrows
-- Whoever holds them.
DELETE FROM addon_updates WHERE created_at < sqlc.arg(before)::BIGINT;

-- name: DeleteAddonData :exec
DELETE FROM addon_kv WHERE addon_id = $1;

-- name: DeleteAddonCursor :exec
DELETE FROM addon_cursors WHERE addon_id = $1;

-- name: ListAddonSources :many
SELECT * FROM addon_sources ORDER BY id;

-- name: GetAddonSource :one
SELECT * FROM addon_sources WHERE id = $1;

-- name: AddAddonSource :one
INSERT INTO addon_sources (url, key, title, added_by, added_at, fetched_at, error)
VALUES ($1, $2, $3, $4, $5, $6, '')
RETURNING *;

-- name: SetAddonSourceFetch :exec
UPDATE addon_sources SET fetched_at = $2, error = $3 WHERE id = $1;

-- name: SetAddonSourceKey :exec
UPDATE addon_sources SET key = $2 WHERE id = $1;

-- name: DeleteAddonSource :exec
DELETE FROM addon_sources WHERE id = $1;

-- name: CountAddonSources :one
SELECT count(*) FROM addon_sources;

-- name: ListAddonOrigins :many
SELECT * FROM addon_origins ORDER BY addon_id;

-- name: UpsertAddonOrigin :exec
INSERT INTO addon_origins (addon_id, source_id) VALUES ($1, $2)
ON CONFLICT (addon_id) DO UPDATE SET source_id = EXCLUDED.source_id;

-- name: DeleteAddonOrigin :exec
DELETE FROM addon_origins WHERE addon_id = $1;

-- name: DeleteAddonOriginsOf :exec
DELETE FROM addon_origins WHERE source_id = $1;

-- name: ListAddonCommunity :many
SELECT * FROM addon_community ORDER BY addon_id;

-- name: UpsertAddonCommunity :exec
INSERT INTO addon_community (addon_id, repo, key) VALUES ($1, $2, $3)
ON CONFLICT (addon_id) DO UPDATE SET repo = EXCLUDED.repo, key = EXCLUDED.key;

-- name: DeleteAddonCommunity :exec
DELETE FROM addon_community WHERE addon_id = $1;

-- name: ListAddonClaims :many
SELECT * FROM addon_id_claims ORDER BY addon_id;

-- name: ClaimAddonID :exec
INSERT INTO addon_id_claims (addon_id, source_id) VALUES ($1, $2)
ON CONFLICT (addon_id) DO NOTHING;

-- name: ReleaseAddonClaim :exec
DELETE FROM addon_id_claims WHERE addon_id = $1 AND source_id = $2;

-- name: LockAddonSources :exec
SELECT pg_advisory_xact_lock(hashtextextended('mikan-addon-sources', 0));
-- name: ClaimAddonGrantKey :execrows
-- The key of a grant, taken before the grant: 0 rows is a key already used (a repeat). A
-- concurrent claim of the same key waits for the first one's commit.
INSERT INTO addon_grant_keys (addon_id, key, user_id, result, created_at) VALUES ($1, $2, $3, '', $4)
ON CONFLICT (addon_id, key) DO NOTHING;

-- name: SetAddonGrantResult :exec
UPDATE addon_grant_keys SET result = $3 WHERE addon_id = $1 AND key = $2;

-- name: GetAddonGrantKey :one
SELECT * FROM addon_grant_keys WHERE addon_id = $1 AND key = $2;

-- name: DeleteAddonGrantKeys :exec
DELETE FROM addon_grant_keys WHERE addon_id = $1;
