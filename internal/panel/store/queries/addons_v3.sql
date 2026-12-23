-- name: GetAddonInstallV3 :many
-- An installation with the slots of its grant, a row a slot, or one row without a slot when it
-- has no grant. Only protocol 3 runs: a stopped installation of v1 or v2 that step 10 kept is
-- not found.
SELECT i.iid, i.ref, i.version, i.tier, i.state, i.state_reason, i.source_kind, i.source_id, i.manifest_sha256,
  EXISTS (SELECT 1 FROM addon_chat_grants h WHERE h.iid = i.iid AND h.revoked_at IS NULL AND h.username <> '') AS public_chats,
  g.slot, g.rev AS grant_rev, COALESCE(g.asked_rev, g.rev, 0)::BIGINT AS asked_rev, g.state AS grant_state, g.suspend_reason, g.suspended_at, g.digest AS grant_digest,
  g.manifest_sha256 AS grant_manifest_sha256, g.consent_sha256,
  COALESCE(g.permissions::TEXT, '{}')::TEXT AS permissions,
  COALESCE(g.segments::TEXT, '{}')::TEXT AS segments, g.contacts_window_days, g.denied_optional,
  COALESCE(g.inactive::TEXT, '[]')::TEXT AS inactive, g.events, g.ui_bundle, g.payment_provider, g.approved_by, g.approved_epoch, g.dev_until
FROM addon_installs i
LEFT JOIN addon_grants_v3 g ON g.iid = i.iid
WHERE i.iid = $1 AND i.protocol = 3;

-- name: InsertAddonToken :exec
INSERT INTO addon_tokens (hash, iid, epoch, digest, addr, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: TrimAddonTokens :exec
-- Keeps the newest keep tokens of (iid, epoch) by the order they were issued in. Expired
-- ones stay until pushed out or swept an hour after their end (PruneAddonTokens), so a late
-- request with one still answers token_expired.
DELETE FROM addon_tokens t
WHERE t.iid = sqlc.arg(iid) AND t.epoch = sqlc.arg(epoch)
  AND t.seq NOT IN (
    SELECT k.seq FROM addon_tokens k
    WHERE k.iid = sqlc.arg(iid) AND k.epoch = sqlc.arg(epoch)
    ORDER BY k.seq DESC
    LIMIT sqlc.arg(keep)::INT);

-- name: GetAddonToken :one
SELECT hash, iid, epoch, digest, addr, created_at, expires_at FROM addon_tokens WHERE hash = $1;

-- name: DeleteAddonTokens :execrows
DELETE FROM addon_tokens WHERE iid = $1;

-- name: DeleteAddonInteractions :execrows
-- What iid asked the subscribers goes with them: an answer to it counts no more.
WITH questions AS (DELETE FROM addon_questions q WHERE q.iid = sqlc.arg(iid)::TEXT)
DELETE FROM addon_interactions i WHERE i.iid = sqlc.arg(iid);

-- name: GetAddonInteraction :one
SELECT * FROM addon_interactions WHERE iid = $1 AND hash = $2;

-- name: ListAddonObjectSources :many
SELECT source FROM addon_object_access
WHERE iid = $1 AND kind = $2 AND object_id = $3
  AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)
ORDER BY source;

-- name: IsAddonContact :one
SELECT EXISTS (
  SELECT 1 FROM addon_contacts WHERE iid = $1 AND tg_id = $2 AND last_at >= sqlc.arg(since)::BIGINT
) AS contact;

-- name: GetAddonIdempotency :one
SELECT * FROM addon_idempotency WHERE iid = $1 AND key = $2 AND expires_at > sqlc.arg(now)::BIGINT;

-- name: PruneAddonIdempotency :execrows
-- One batch of the sweep (v3store.Sweep) by the table's index on the time, as the four after
-- it. The outer condition repeats the inner one: the outer scan goes by the index too, and a
-- row renewed meanwhile (a key taken again past its term, a new end of an interaction or of
-- what it opened) is not deleted.
DELETE FROM addon_idempotency
WHERE expires_at <= sqlc.arg(now)::BIGINT AND (iid, key) IN (
  SELECT d.iid, d.key FROM addon_idempotency d
  WHERE d.expires_at <= sqlc.arg(now)::BIGINT
  LIMIT sqlc.arg(batch)::INT);

-- name: PruneAddonBudgetUse :execrows
DELETE FROM addon_budget_use
WHERE window_start <= sqlc.arg(before)::BIGINT AND (iid, scope, budget, window_start) IN (
  SELECT u.iid, u.scope, u.budget, u.window_start FROM addon_budget_use u
  WHERE u.window_start <= sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);

-- name: PruneAddonTokens :execrows
DELETE FROM addon_tokens
WHERE expires_at <= sqlc.arg(before)::BIGINT AND hash IN (
  SELECT t.hash FROM addon_tokens t
  WHERE t.expires_at <= sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);

-- name: PruneAddonInteractions :execrows
DELETE FROM addon_interactions
WHERE expires_at <= sqlc.arg(before)::BIGINT AND hash IN (
  SELECT i.hash FROM addon_interactions i
  WHERE i.expires_at <= sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);

-- name: PruneAddonObjectAccess :execrows
-- What an interaction or a slot opened; own has no end (NULL) and stays.
DELETE FROM addon_object_access
WHERE expires_at <= sqlc.arg(now)::BIGINT AND (iid, kind, object_id, source) IN (
  SELECT a.iid, a.kind, a.object_id, a.source FROM addon_object_access a
  WHERE a.expires_at IS NOT NULL AND a.expires_at <= sqlc.arg(now)::BIGINT
  LIMIT sqlc.arg(batch)::INT);

-- name: PruneRemovedAddonKV :execrows
-- The KV of installations removed before (§9.4: kept 30 days), a batch at a time. The rows of
-- the installations go after it (PruneRemovedAddonInstalls): another installation that takes a
-- freed iid finds none of the KV of the one before. A batch passes over an installation whose
-- row a transaction holds and holds the rows of the others until it ends: the pair taking its
-- row back (v3store.RemovedKeep) gets the KV whole or none of it.
DELETE FROM addon_kv
WHERE (addon_id, key) IN (
  SELECT k.addon_id, k.key FROM addon_installs i
  JOIN addon_kv k ON k.addon_id = i.iid
  WHERE i.removed_at <= sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT
  FOR SHARE OF i SKIP LOCKED);

-- name: PruneRemovedAddonInstalls :execrows
-- Installations removed before whose KV is gone, with what refers to them (ON DELETE CASCADE):
-- the handles of their accounts above all. One taken back meanwhile has no removed_at, and one
-- a transaction holds waits for the next round.
DELETE FROM addon_installs
WHERE removed_at <= sqlc.arg(before)::BIGINT AND iid IN (
  SELECT i.iid FROM addon_installs i
  WHERE i.removed_at <= sqlc.arg(before)::BIGINT
    AND NOT EXISTS (SELECT 1 FROM addon_kv k WHERE k.addon_id = i.iid)
  LIMIT sqlc.arg(batch)::INT
  FOR UPDATE SKIP LOCKED);

-- name: PruneAddonManifests :execrows
-- Unsigned manifests, the admin's own of local/<name>, that no installation and no slot of a
-- grant refers to. A signed one stays for good: a version is the bytes the panel first took
-- signed, and a rollback to it long after its update has to meet them
-- (addon_manifests_signed_version). A table that comes to refer to manifests joins the
-- conditions: its foreign key would refuse the batch rather than lose a row. A manifest a
-- transaction holds waits for the next round: an installation locks the one it takes again
-- before it refers to it.
DELETE FROM addon_manifests
WHERE sha256 IN (
  SELECT m.sha256 FROM addon_manifests m
  WHERE m.publisher_fp = ''
    AND NOT EXISTS (SELECT 1 FROM addon_installs i WHERE i.manifest_sha256 = m.sha256)
    AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.manifest_sha256 = m.sha256)
  LIMIT sqlc.arg(batch)::INT
  FOR UPDATE SKIP LOCKED);

-- name: SpendAddonBudget :execrows
-- No row written: the amount would pass the limit, on the first spending of the window too.
INSERT INTO addon_budget_use (iid, scope, budget, window_start, used)
SELECT sqlc.arg(iid)::TEXT, sqlc.arg(scope)::TEXT, sqlc.arg(budget)::TEXT, sqlc.arg(window_start)::BIGINT, sqlc.arg(amount)::BIGINT
WHERE sqlc.arg(amount)::BIGINT <= sqlc.arg(budget_limit)::BIGINT
ON CONFLICT (iid, scope, budget, window_start) DO UPDATE SET used = addon_budget_use.used + EXCLUDED.used
WHERE addon_budget_use.used + EXCLUDED.used <= sqlc.arg(budget_limit)::BIGINT;

-- name: RefundAddonBudget :exec
-- Gives back what a refused call spent in its window. It never takes the count below zero,
-- and a window already swept has nothing left to give back.
UPDATE addon_budget_use SET used = used - sqlc.arg(amount)::BIGINT
WHERE iid = sqlc.arg(iid)::TEXT AND scope = sqlc.arg(scope)::TEXT AND budget = sqlc.arg(budget)::TEXT
  AND window_start = sqlc.arg(window_start)::BIGINT AND used >= sqlc.arg(amount)::BIGINT;

-- name: AddonObjectInSegment :one
-- Whether a subscription (kind user), or an account (kind account) with at least one
-- subscription, is in the admin's segment (§4.1): every non-empty list must hold. The group
-- is the subscription's own or its tariff's; the state is domain.State's as CountUserStates
-- works it out (keep the three alike). annotations are <iid>:x.<ns>.<key>=<value>, of which the subscription
-- must carry each, put by the installation iid, which is not removed: the segment's own (v3store.carriedOf).
SELECT EXISTS (
  SELECT 1 FROM users u
  LEFT JOIN user_group_members m ON m.user_id = u.id
  LEFT JOIN user_group_tariffs gt ON gt.tariff_id = u.tariff_id
  WHERE CASE sqlc.arg(kind)::TEXT
      WHEN 'user' THEN u.id = sqlc.arg(id)::BIGINT
      WHEN 'account' THEN u.id IN (SELECT l.user_id FROM tg_links l WHERE l.tg_id = sqlc.arg(id)::BIGINT)
      ELSE false END
    AND (cardinality(sqlc.arg(tariffs)::BIGINT[]) = 0 OR u.tariff_id = ANY(sqlc.arg(tariffs)::BIGINT[]))
    AND (cardinality(sqlc.arg(groups)::BIGINT[]) = 0 OR COALESCE(m.group_id, gt.group_id) = ANY(sqlc.arg(groups)::BIGINT[]))
    AND (cardinality(sqlc.arg(folders)::BIGINT[]) = 0 OR u.folder_id = ANY(sqlc.arg(folders)::BIGINT[]))
    AND (cardinality(sqlc.arg(tags)::TEXT[]) = 0 OR u.tags::JSONB ?| sqlc.arg(tags)::TEXT[])
    AND (cardinality(sqlc.arg(states)::TEXT[]) = 0 OR CASE
      WHEN u.status = 'disabled' THEN 'disabled'
      WHEN u.expires_at IS NOT NULL AND u.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
      WHEN u.traffic_limit IS NOT NULL AND u.used_up + u.used_down >= u.traffic_limit
        AND COALESCE((SELECT SUM(g.remaining) FROM traffic_grants g WHERE g.user_id = u.id AND g.pool_id IS NULL
          AND g.remaining > 0 AND (g.expires_at IS NULL OR g.expires_at > sqlc.arg(now)::BIGINT)), 0) <= 0 THEN 'limited'
      WHEN u.expires_at IS NOT NULL AND u.expires_at - sqlc.arg(now)::BIGINT <= sqlc.arg(expiring_within)::BIGINT THEN 'expiring'
      ELSE 'active' END = ANY(sqlc.arg(states)::TEXT[]))
    AND (cardinality(sqlc.arg(annotations)::TEXT[]) = 0 OR sqlc.arg(annotations)::TEXT[] <@ ARRAY(
      SELECT a.iid || ':x.' || split_part(i.ref, '/', 1) || '.' || a.key || '=' || a.value
      FROM addon_annotations a JOIN addon_installs i ON i.iid = a.iid
      WHERE a.user_id = u.id AND i.state <> 'removed'))
) AS in_segment;
