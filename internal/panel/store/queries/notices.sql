-- name: ListDueTermNotices :many
-- The notices of terms (expired, or 1 day or 3 days before the end) that are due and were not
-- told, a page in the order of the ends, whoever the subscription belongs to. A term that waits
-- for its first connection is left out: nothing of it runs yet, and the end it shows moves on
-- with the clock, which would make every round a new notice.
SELECT u.id, k.kind::TEXT AS kind, u.expires_at::BIGINT AS period
FROM users u
CROSS JOIN LATERAL (SELECT CASE WHEN u.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
  WHEN u.expires_at <= sqlc.arg(in_a_day)::BIGINT THEN 'expire_1d' ELSE 'expire_3d' END AS kind) k
WHERE (u.expires_at, u.id) > (sqlc.arg(after_period)::BIGINT, sqlc.arg(after_id)::BIGINT) AND u.expires_at <= sqlc.arg(in_three_days)::BIGINT
  AND u.status <> 'disabled'
  AND NOT EXISTS (SELECT 1 FROM user_starts s WHERE s.user_id = u.id)
  AND NOT EXISTS (SELECT 1 FROM tg_notices n WHERE n.user_id = u.id AND n.kind = k.kind AND n.period = u.expires_at)
ORDER BY u.expires_at, u.id LIMIT sqlc.arg(lim);

-- name: ListDueTrafficNotices :many
-- The same of the traffic, a page by id: 90% of the limit is used, or all of it, and nothing is
-- left of the main grants. It reads users whole: a partial index over the counters would cost
-- every write of the traffic its HOT update. 90% is limit - limit / 10, which no limit overflows.
SELECT u.id, k.kind::TEXT AS kind, u.period_start AS period
FROM users u
CROSS JOIN LATERAL (SELECT CASE WHEN u.used_up + u.used_down >= u.traffic_limit THEN 'traffic_100' ELSE 'traffic_90' END AS kind) k
WHERE u.id > sqlc.arg(after_id) AND u.status <> 'disabled'
  AND u.traffic_limit > 0 AND u.used_up + u.used_down >= u.traffic_limit - u.traffic_limit / 10
  AND NOT EXISTS (SELECT 1 FROM traffic_grants g WHERE g.user_id = u.id AND g.pool_id IS NULL AND g.remaining > 0
    AND (g.expires_at IS NULL OR g.expires_at > sqlc.arg(now)::BIGINT))
  AND NOT EXISTS (SELECT 1 FROM user_starts s WHERE s.user_id = u.id)
  AND NOT EXISTS (SELECT 1 FROM tg_notices n WHERE n.user_id = u.id AND n.kind = k.kind AND n.period = u.period_start)
ORDER BY u.id LIMIT sqlc.arg(lim);

-- name: ClaimNotices :many
-- Records as told those of the notices (arrays of one length) that are still due, and gives them
-- with the account of the subscription (0: none): one extended, disabled, reset or given traffic
-- since the page was read, or waiting for its first connection since, is not. The subscriptions are held till the commit, so nothing of that
-- comes between the check and the event; one that is being changed right now is skipped, not
-- waited for, and the next round looks at it again.
WITH held AS (
  SELECT u.id, t.kind, t.period
  FROM (SELECT unnest(sqlc.arg(user_ids)::BIGINT[]) AS user_id, unnest(sqlc.arg(kinds)::TEXT[]) AS kind, unnest(sqlc.arg(periods)::BIGINT[]) AS period) t
  JOIN users u ON u.id = t.user_id
  WHERE u.status <> 'disabled' AND NOT EXISTS (SELECT 1 FROM user_starts s WHERE s.user_id = u.id) AND CASE
    WHEN t.kind NOT IN ('traffic_90', 'traffic_100') THEN u.expires_at = t.period
    ELSE u.period_start = t.period
      AND u.used_up + u.used_down >= u.traffic_limit - CASE t.kind WHEN 'traffic_90' THEN u.traffic_limit / 10 ELSE 0 END
      AND NOT EXISTS (SELECT 1 FROM traffic_grants g WHERE g.user_id = u.id AND g.pool_id IS NULL AND g.remaining > 0
        AND (g.expires_at IS NULL OR g.expires_at > sqlc.arg(now)::BIGINT)) END
  FOR SHARE OF u SKIP LOCKED
), told AS (
  INSERT INTO tg_notices (user_id, kind, period, sent_at) SELECT held.id, held.kind, held.period, sqlc.arg(now)::BIGINT FROM held
  ON CONFLICT DO NOTHING RETURNING user_id, kind, period
)
SELECT told.user_id, told.kind, told.period, COALESCE(l.tg_id, 0)::BIGINT AS tg_id
FROM told LEFT JOIN tg_links l ON l.user_id = told.user_id
ORDER BY told.user_id;

-- name: PruneTgNotices :exec
-- Forgets the notices told long ago, but not one of a traffic period that still runs: without a
-- reset it runs for years, and its notice would come again.
DELETE FROM tg_notices n WHERE n.sent_at < sqlc.arg(before)
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = n.user_id AND n.kind IN ('traffic_90', 'traffic_100') AND u.period_start = n.period);
