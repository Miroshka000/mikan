-- name: MarkAddonEgressFile :execrows
-- A file of the egress proxy's spool is taken in, in the transaction that writes what it holds. No
-- row written: it was taken in before.
INSERT INTO addon_egress_files (name, at) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING;

-- name: KeepAddonEgressFile :exec
-- A file taken in before is still in the spool, as it could not be removed: its name stays past
-- the sweep (PruneAddonEgressFiles), or the file would be taken in anew. Written once an hour,
-- however often the panel meets the file.
UPDATE addon_egress_files SET at = sqlc.arg(at)::BIGINT WHERE name = $1 AND at <= sqlc.arg(at)::BIGINT - 3600;

-- name: LockAddonEgressInstalls :many
-- Those of iids that are installations, removed ones in their 30 days too, held against their
-- deletion until the transaction ends. It comes before any row of theirs is written, as a removal
-- locks the installation before it deletes its budgets (LockAddonInstallV3): in the other order the
-- two would wait for each other.
SELECT iid FROM addon_installs WHERE iid = ANY(sqlc.arg(iids)::TEXT[]) ORDER BY iid FOR KEY SHARE;

-- name: LookUpAddonEgressHours :many
-- What the journal has already of the hours some rows of kind come for, an answer for each of them
-- in their order: whether the row itself is there, how many rows its hour has, both kinds, and how
-- many of those did not go through (their result is not ok).
SELECT (l.iid IS NOT NULL)::BOOLEAN AS there, COALESCE(h.rows, 0)::BIGINT AS rows, COALESCE(h.failed, 0)::BIGINT AS failed
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(hours)::BIGINT[]) AS hour,
             unnest(sqlc.arg(hosts)::TEXT[]) AS host, unnest(sqlc.arg(ports)::INT[]) AS port,
             unnest(sqlc.arg(results)::TEXT[]) AS result, generate_subscripts(sqlc.arg(iids)::TEXT[], 1) AS nth) AS t
LEFT JOIN addon_egress_log l ON l.iid = t.iid AND l.hour = t.hour AND l.host = t.host AND l.port = t.port
  AND l.kind = sqlc.arg(kind)::TEXT AND l.result = t.result
LEFT JOIN (
  SELECT c.iid, c.hour, count(*) AS rows, count(*) FILTER (WHERE c.result <> sqlc.arg(ok)::TEXT) AS failed
  FROM (SELECT DISTINCT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(hours)::BIGINT[]) AS hour) AS p
  JOIN addon_egress_log c ON c.iid = p.iid AND c.hour = p.hour
  GROUP BY c.iid, c.hour) AS h ON h.iid = t.iid AND h.hour = t.hour
ORDER BY t.nth;

-- name: AddAddonEgressLog :exec
-- Rows of kind added to the journal in one statement, no two of one key, each to the counts its row
-- has: no count goes over most, so that none ever leaves BIGINT.
INSERT INTO addon_egress_log AS l (iid, hour, host, port, kind, result, conns, up, down, with_secret)
SELECT t.iid, t.hour, t.host, t.port, sqlc.arg(kind)::TEXT, t.result, t.conns, t.up, t.down, t.with_secret
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(hours)::BIGINT[]) AS hour,
             unnest(sqlc.arg(hosts)::TEXT[]) AS host, unnest(sqlc.arg(ports)::INT[]) AS port,
             unnest(sqlc.arg(results)::TEXT[]) AS result, unnest(sqlc.arg(conns)::BIGINT[]) AS conns,
             unnest(sqlc.arg(ups)::BIGINT[]) AS up, unnest(sqlc.arg(downs)::BIGINT[]) AS down,
             unnest(sqlc.arg(with_secrets)::BIGINT[]) AS with_secret) AS t
ON CONFLICT (iid, hour, host, port, kind, result) DO UPDATE SET
  conns = LEAST(l.conns + EXCLUDED.conns, sqlc.arg(most)::BIGINT),
  up = LEAST(l.up + EXCLUDED.up, sqlc.arg(most)::BIGINT),
  down = LEAST(l.down + EXCLUDED.down, sqlc.arg(most)::BIGINT),
  with_secret = LEAST(l.with_secret + EXCLUDED.with_secret, sqlc.arg(most)::BIGINT);

-- name: RaiseAddonEgressMeters :exec
-- The readings of the proxy's odometer, the highest of a day kept: one that comes late, or again,
-- lowers and adds nothing. A removed installation has no budgets any more (§9.4) and gets none.
INSERT INTO addon_budget_use AS u (iid, scope, budget, window_start, used)
SELECT i.iid, sqlc.arg(scope)::TEXT, sqlc.arg(budget)::TEXT, t.day, t.bytes
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(days)::BIGINT[]) AS day,
             unnest(sqlc.arg(bytes)::BIGINT[]) AS bytes) AS t
JOIN addon_installs i ON i.iid = t.iid AND i.state <> 'removed'
ON CONFLICT (iid, scope, budget, window_start) DO UPDATE SET used = EXCLUDED.used
WHERE u.used < EXCLUDED.used;

-- name: ListAddonEgressUse :many
-- What iids have spent of budget in the window of a day, by scope; no row where nothing was.
SELECT iid, scope, used FROM addon_budget_use
WHERE iid = ANY(sqlc.arg(iids)::TEXT[]) AND scope = ANY(sqlc.arg(scopes)::TEXT[])
  AND budget = sqlc.arg(budget)::TEXT AND window_start = sqlc.arg(day)::BIGINT;

-- name: ReserveAddonEgress :execrows
-- Takes amount of a day's budget for a request of net/fetch that is about to go out. The budget has
-- two rows, what net/fetch spends (fetch_scope) and what the proxy metered (meter_scope), and
-- budget_limit bounds them together. No row written: the amount does not fit, or the installation
-- is removed. Of two requests at once the second waits for the first's row and is held to the sum;
-- what the proxy carries meanwhile the next reading tells.
WITH metered AS (
  SELECT COALESCE(max(m.used), 0)::BIGINT AS used FROM addon_budget_use m
  WHERE m.iid = sqlc.arg(iid)::TEXT AND m.scope = sqlc.arg(meter_scope)::TEXT
    AND m.budget = sqlc.arg(budget)::TEXT AND m.window_start = sqlc.arg(day)::BIGINT)
INSERT INTO addon_budget_use AS u (iid, scope, budget, window_start, used)
SELECT i.iid, sqlc.arg(fetch_scope)::TEXT, sqlc.arg(budget)::TEXT, sqlc.arg(day)::BIGINT, sqlc.arg(amount)::BIGINT
FROM addon_installs i, metered
WHERE i.iid = sqlc.arg(iid)::TEXT AND i.state <> 'removed'
  AND metered.used + sqlc.arg(amount)::BIGINT <= sqlc.arg(budget_limit)::BIGINT
FOR KEY SHARE OF i
ON CONFLICT (iid, scope, budget, window_start) DO UPDATE SET used = u.used + EXCLUDED.used
WHERE (SELECT metered.used FROM metered) + u.used + EXCLUDED.used <= sqlc.arg(budget_limit)::BIGINT;

-- name: SettleAddonEgress :exec
-- Corrects by change, up or down, what a request took of its day once it is over: what went out
-- counts whatever the limit. A row a removal deleted meanwhile stays gone.
UPDATE addon_budget_use SET used = GREATEST(used + sqlc.arg(change)::BIGINT, 0)
WHERE iid = sqlc.arg(iid)::TEXT AND scope = sqlc.arg(scope)::TEXT AND budget = sqlc.arg(budget)::TEXT
  AND window_start = sqlc.arg(day)::BIGINT;

-- name: PruneAddonEgressLog :execrows
-- One batch of the sweep (v3store.Sweep), as PruneAddonIdempotency.
DELETE FROM addon_egress_log
WHERE hour < sqlc.arg(before)::BIGINT AND (iid, hour, host, port, kind, result) IN (
  SELECT l.iid, l.hour, l.host, l.port, l.kind, l.result FROM addon_egress_log l
  WHERE l.hour < sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);

-- name: PruneAddonEgressFiles :execrows
DELETE FROM addon_egress_files
WHERE at < sqlc.arg(before)::BIGINT AND name IN (
  SELECT f.name FROM addon_egress_files f
  WHERE f.at < sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);
