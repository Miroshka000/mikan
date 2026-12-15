-- Speed boost runtime state and FUP warmup queries (#368).

-- name: GetUserBoost :one
SELECT * FROM user_boosts WHERE user_id = $1;

-- name: ListUserBoosts :many
SELECT * FROM user_boosts ORDER BY user_id;

-- name: ListUserBoostsOf :many
SELECT * FROM user_boosts WHERE user_id = ANY(sqlc.arg(user_ids)::bigint[]) ORDER BY user_id;

-- name: LockUserBoostsForUsers :many
SELECT * FROM user_boosts WHERE user_id = ANY(sqlc.arg(user_ids)::bigint[]) ORDER BY user_id FOR UPDATE;

-- name: UpsertUserBoost :one
INSERT INTO user_boosts (user_id, speed_mbps, unlimited, expires_at, volume_bytes, remaining_bytes, exclude_fup, source, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (user_id) DO UPDATE SET
  speed_mbps = excluded.speed_mbps,
  unlimited = excluded.unlimited,
  expires_at = excluded.expires_at,
  volume_bytes = excluded.volume_bytes,
  remaining_bytes = excluded.remaining_bytes,
  exclude_fup = excluded.exclude_fup,
  source = excluded.source,
  created_at = excluded.created_at
RETURNING *;

-- name: UpsertTariffAutoBoostBatch :exec
-- Grants tariff-triggered auto-boosts for one or more users while keeping an active manual
-- boost that ends later (or has no time expiry).
INSERT INTO user_boosts (user_id, speed_mbps, unlimited, expires_at, volume_bytes, remaining_bytes, exclude_fup, source, created_at)
SELECT
  unnest(sqlc.arg(user_ids)::bigint[]),
  unnest(sqlc.arg(speed_mbps)::bigint[]),
  unnest(sqlc.arg(unlimited)::boolean[]),
  NULLIF(unnest(sqlc.arg(expires_at)::bigint[]), 0),
  NULLIF(unnest(sqlc.arg(volume_bytes)::bigint[]), 0),
  NULLIF(unnest(sqlc.arg(volume_bytes)::bigint[]), 0),
  unnest(sqlc.arg(exclude_fup)::boolean[]),
  'tariff',
  sqlc.arg(created_at)::bigint
ORDER BY 1
ON CONFLICT (user_id) DO UPDATE SET
  speed_mbps = excluded.speed_mbps,
  unlimited = excluded.unlimited,
  expires_at = excluded.expires_at,
  volume_bytes = excluded.volume_bytes,
  remaining_bytes = excluded.remaining_bytes,
  exclude_fup = excluded.exclude_fup,
  source = excluded.source,
  created_at = excluded.created_at
WHERE NOT (
  user_boosts.source = 'manual'
  AND (user_boosts.expires_at IS NULL OR user_boosts.expires_at > excluded.created_at)
  AND (user_boosts.remaining_bytes IS NULL OR user_boosts.remaining_bytes > 0)
  AND (
    user_boosts.expires_at IS NULL
    OR (excluded.expires_at IS NOT NULL AND user_boosts.expires_at >= excluded.expires_at)
  )
);

-- name: ListUsersResetBoostConfig :many
-- Loads user and tariff auto-boost settings for a batch of resetting users in one query.
SELECT u.id, u.speed_limit, u.boost AS user_boost, t.boost AS tariff_boost
FROM users u
LEFT JOIN tariffs t ON t.id = u.tariff_id
WHERE u.id = ANY(sqlc.arg(user_ids)::bigint[])
  AND (u.boost IS NOT NULL OR t.boost IS NOT NULL)
ORDER BY u.id;

-- name: SetUserBoostRemaining :exec
UPDATE user_boosts SET remaining_bytes = $1 WHERE user_id = $2;

-- name: DeleteUserBoost :execrows
DELETE FROM user_boosts WHERE user_id = $1;

-- name: DeleteUserBoosts :execrows
DELETE FROM user_boosts WHERE user_id = ANY(sqlc.arg(user_ids)::bigint[]);

-- name: DeleteExpiredUserBoosts :execrows
DELETE FROM user_boosts
WHERE (expires_at IS NOT NULL AND expires_at <= sqlc.arg(now)::BIGINT)
   OR (remaining_bytes IS NOT NULL AND remaining_bytes <= 0);

-- name: AddFUPTrafficMinuteBatch :exec
-- Records FUP-eligible traffic per user and minute with separate main and all totals.
INSERT INTO fup_traffic_minute (user_id, minute, main_bytes, all_bytes)
SELECT unnest(sqlc.arg(user_ids)::bigint[]), sqlc.arg(minute)::bigint, unnest(sqlc.arg(main_bytes)::bigint[]), unnest(sqlc.arg(all_bytes)::bigint[])
ORDER BY 1
ON CONFLICT (user_id, minute) DO UPDATE SET
  main_bytes = fup_traffic_minute.main_bytes + excluded.main_bytes,
  all_bytes  = fup_traffic_minute.all_bytes  + excluded.all_bytes;

-- name: ListRecentFUPTrafficMinutesForUsers :many
-- Minute-level FUP traffic for the subset of users that actually have an effective FUP policy.
SELECT user_id, minute, main_bytes, all_bytes
FROM fup_traffic_minute
WHERE minute >= sqlc.arg(since_minute)::BIGINT
  AND user_id = ANY(sqlc.arg(user_ids)::bigint[])
ORDER BY user_id, minute;

-- name: DeleteOldFUPTrafficMinutes :exec
-- Prunes minute-level FUP traffic older than the maximum 24h rolling window.
DELETE FROM fup_traffic_minute WHERE minute < sqlc.arg(before_minute)::BIGINT;

-- name: ListTariffSpeedPolicies :many
-- FUP and boost configurations of all tariffs (including archived ones still held by subscribers).
SELECT id, speed_limit, fup, boost FROM tariffs ORDER BY id;
