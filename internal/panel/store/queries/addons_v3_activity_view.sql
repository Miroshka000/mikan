-- What an installation did, for the admin (§6.9): every query is of one installation from an hour on, by
-- the first two columns of a primary key. The sums end at 2^53-1, the last whole number a browser has.

-- name: ListAddonAudit :many
-- A page of the journal of what iid did, the latest first, by the index audit_log_addon.
SELECT * FROM audit_log
WHERE addon_iid = sqlc.arg(iid)::TEXT AND id < sqlc.arg(before_id)::BIGINT
ORDER BY id DESC LIMIT sqlc.arg(lim)::BIGINT;

-- name: SumAddonReads :many
-- What iid read, the most often first. The rows are few: a scope of the contract with a selector of its own.
SELECT what AS scope, detail AS selector, LEAST(sum(calls), 9007199254740991)::BIGINT AS calls, LEAST(sum(objects), 9007199254740991)::BIGINT AS objects
FROM addon_activity WHERE iid = sqlc.arg(iid)::TEXT AND hour >= sqlc.arg(since)::BIGINT AND kind = 'read'
GROUP BY what, detail ORDER BY 3 DESC, what, detail;

-- name: SumAddonRefusals :many
-- What iid was refused, the most often first. refusals is how many pairs of a code and an operation there
-- are in all: an addon comes to as many as it likes to try.
SELECT what AS code, detail AS operation, LEAST(sum(calls), 9007199254740991)::BIGINT AS calls, count(*) OVER () AS refusals
FROM addon_activity WHERE iid = sqlc.arg(iid)::TEXT AND hour >= sqlc.arg(since)::BIGINT AND kind = 'refused'
GROUP BY what, detail ORDER BY 3 DESC, what, detail LIMIT sqlc.arg(lim)::BIGINT;

-- name: SumAddonBotUse :many
SELECT kind, LEAST(sum(n), 9007199254740991)::BIGINT AS n
FROM addon_bot_use WHERE iid = sqlc.arg(iid)::TEXT AND hour >= sqlc.arg(since)::BIGINT
GROUP BY kind ORDER BY 2 DESC, kind;

-- name: SumAddonEgress :many
-- The hosts iid went to or was not let to, those with the most traffic first, then those with the most
-- refusals. hosts is how many there are in all: an addon can make up any number of names.
SELECT host, port,
  LEAST(COALESCE(sum(conns) FILTER (WHERE result = sqlc.arg(ok)::TEXT), 0), 9007199254740991)::BIGINT AS conns,
  LEAST(COALESCE(sum(conns) FILTER (WHERE result <> sqlc.arg(ok)::TEXT), 0), 9007199254740991)::BIGINT AS failed,
  COALESCE(array_agg(DISTINCT result) FILTER (WHERE result <> sqlc.arg(ok)::TEXT), '{}')::TEXT[] AS failures,
  LEAST(sum(up), 9007199254740991)::BIGINT AS up, LEAST(sum(down), 9007199254740991)::BIGINT AS down,
  LEAST(sum(with_secret), 9007199254740991)::BIGINT AS with_secret,
  count(*) OVER () AS hosts
FROM addon_egress_log WHERE iid = sqlc.arg(iid)::TEXT AND hour >= sqlc.arg(since)::BIGINT
GROUP BY host, port
ORDER BY sum(up) + sum(down) DESC, 4 DESC, host, port LIMIT sqlc.arg(lim)::BIGINT;

-- name: ListAddonHours :many
-- The hours in which iid read, was refused, wrote as the bot or went out, with how much of each. refused is
-- whatever did not go through: calls of the API, those of the bot (refused:<code>) and connections outside.
SELECT hour, LEAST(sum(objects), 9007199254740991)::BIGINT AS objects, LEAST(sum(refused), 9007199254740991)::BIGINT AS refused,
  LEAST(sum(messages), 9007199254740991)::BIGINT AS messages,
  LEAST(sum(bytes), 9007199254740991)::BIGINT AS bytes
FROM (
  SELECT a.hour, sum(a.objects) AS objects, COALESCE(sum(a.calls) FILTER (WHERE a.kind = 'refused'), 0) AS refused, 0::NUMERIC AS messages, 0::NUMERIC AS bytes
  FROM addon_activity a WHERE a.iid = sqlc.arg(iid)::TEXT AND a.hour >= sqlc.arg(since)::BIGINT GROUP BY a.hour
  UNION ALL
  SELECT b.hour, 0, COALESCE(sum(b.n) FILTER (WHERE b.kind LIKE 'refused:%'), 0), COALESCE(sum(b.n) FILTER (WHERE b.kind IN ('sent', 'edited', 'deleted')), 0), 0
  FROM addon_bot_use b WHERE b.iid = sqlc.arg(iid)::TEXT AND b.hour >= sqlc.arg(since)::BIGINT GROUP BY b.hour
  UNION ALL
  SELECT e.hour, 0, COALESCE(sum(e.conns) FILTER (WHERE e.result <> sqlc.arg(ok)::TEXT), 0), 0, sum(e.up) + sum(e.down)
  FROM addon_egress_log e WHERE e.iid = sqlc.arg(iid)::TEXT AND e.hour >= sqlc.arg(since)::BIGINT GROUP BY e.hour
) AS h GROUP BY hour ORDER BY hour;

-- name: ListAddonBudgetUse :many
-- What iid spent of its budgets in the windows that start at starts.
SELECT scope, budget, window_start, used FROM addon_budget_use
WHERE iid = sqlc.arg(iid)::TEXT AND window_start = ANY(sqlc.arg(starts)::BIGINT[]);

-- name: GetAddonEgressLimit :one
SELECT egress_mib_per_day FROM addon_installs WHERE iid = $1 AND protocol = 3 AND state <> 'removed';

-- name: SetAddonEgressLimit :execrows
-- No row written: the limit is not was any more, or the installation is removed.
UPDATE addon_installs SET egress_mib_per_day = sqlc.narg(mib_per_day)::INTEGER
WHERE iid = sqlc.arg(iid)::TEXT AND protocol = 3 AND state <> 'removed' AND egress_mib_per_day IS NOT DISTINCT FROM sqlc.narg(was)::INTEGER;
