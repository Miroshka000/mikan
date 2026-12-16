-- name: GetAddonInstallV3 :one
-- Only protocol 3 runs: a stopped installation of v1 or v2 that step 10 kept is not found.
SELECT i.iid, i.ref, i.version, i.tier,
  g.rev AS grant_rev, g.state AS grant_state, g.digest AS grant_digest,
  COALESCE(g.permissions::TEXT, '{}')::TEXT AS permissions,
  COALESCE(g.segments::TEXT, '{}')::TEXT AS segments, g.contacts_window_days,
  g.approved_by, g.dev_mode
FROM addon_installs i
LEFT JOIN addon_grants_v3 g ON g.iid = i.iid
WHERE i.iid = $1 AND i.protocol = 3;

-- name: InsertAddonToken :exec
INSERT INTO addon_tokens (hash, iid, epoch, digest, addr, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: TrimAddonTokens :exec
-- Keeps the newest keep tokens of (iid, epoch) by the order they were issued in. Expired
-- ones stay until pushed out, so a late request with one still answers token_expired.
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

-- name: DeleteAddonInteractions :exec
DELETE FROM addon_interactions WHERE iid = $1;

-- name: GetAddonInteraction :one
SELECT * FROM addon_interactions WHERE iid = $1 AND hash = $2;

-- name: ListAddonObjectSources :many
SELECT source FROM addon_object_access
WHERE iid = $1 AND kind = $2 AND object_id = $3
  AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)
ORDER BY source;

-- name: AddAddonOwnObject :exec
INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at)
VALUES ($1, $2, $3, 'own', NULL)
ON CONFLICT DO NOTHING;

-- name: IsAddonContact :one
SELECT EXISTS (
  SELECT 1 FROM addon_contacts WHERE iid = $1 AND tg_id = $2 AND last_at >= sqlc.arg(since)::BIGINT
) AS contact;

-- name: GetAddonIdempotency :one
SELECT * FROM addon_idempotency WHERE iid = $1 AND key = $2 AND expires_at > sqlc.arg(now)::BIGINT;

-- name: SaveAddonIdempotency :execrows
-- Takes the place of an expired answer only: a live one is never overwritten, so a repeat of
-- the key with another request cannot change what the first one got.
INSERT INTO addon_idempotency (iid, key, request_sha256, status, body, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (iid, key) DO UPDATE SET request_sha256 = EXCLUDED.request_sha256,
  status = EXCLUDED.status, body = EXCLUDED.body, created_at = EXCLUDED.created_at,
  expires_at = EXCLUDED.expires_at
WHERE addon_idempotency.expires_at <= EXCLUDED.created_at;

-- name: SpendAddonBudget :execrows
-- No row written: the amount would pass the limit, on the first spending of the window too.
INSERT INTO addon_budget_use (iid, budget, window_start, used)
SELECT sqlc.arg(iid)::TEXT, sqlc.arg(budget)::TEXT, sqlc.arg(window_start)::BIGINT, sqlc.arg(amount)::BIGINT
WHERE sqlc.arg(amount)::BIGINT <= sqlc.arg(budget_limit)::BIGINT
ON CONFLICT (iid, budget, window_start) DO UPDATE SET used = addon_budget_use.used + EXCLUDED.used
WHERE addon_budget_use.used + EXCLUDED.used <= sqlc.arg(budget_limit)::BIGINT;

-- name: AddonObjectInSegment :one
-- Whether a subscription (kind user), or an account (kind account) with at least one
-- subscription, is in the admin's segment (§4.1): every non-empty list must hold. The group
-- is the subscription's own or its tariff's; the state is domain.State's as CountUserStates
-- works it out (keep the three alike).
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
) AS in_segment;
