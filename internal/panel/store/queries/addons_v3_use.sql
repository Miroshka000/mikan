-- name: AddAddonBotUse :exec
-- Counts of what installations did as the bot, no two of one key, added to those their rows have. One
-- of an installation whose row is gone is dropped.
INSERT INTO addon_bot_use AS u (iid, hour, kind, n)
SELECT t.iid, t.hour, t.kind, t.n
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(hours)::BIGINT[]) AS hour,
             unnest(sqlc.arg(kinds)::TEXT[]) AS kind, unnest(sqlc.arg(counts)::BIGINT[]) AS n) AS t
JOIN addon_installs i ON i.iid = t.iid
ORDER BY t.iid, t.hour, t.kind
FOR KEY SHARE OF i
ON CONFLICT (iid, hour, kind) DO UPDATE SET n = u.n + EXCLUDED.n;

-- name: PruneAddonBotUse :execrows
-- One batch of the sweep (v3store.Sweep), as PruneAddonIdempotency.
DELETE FROM addon_bot_use
WHERE hour < sqlc.arg(before)::BIGINT AND (iid, hour, kind) IN (
  SELECT b.iid, b.hour, b.kind FROM addon_bot_use b
  WHERE b.hour < sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);
