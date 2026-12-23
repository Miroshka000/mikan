-- name: AddAddonActivity :exec
-- Counts of what installations read and were refused, no two of one key, added to those their rows
-- have. One of an installation whose row is gone is dropped.
INSERT INTO addon_activity AS a (iid, hour, kind, what, detail, calls, objects)
SELECT t.iid, t.hour, t.kind, t.what, t.detail, t.calls, t.objects
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(hours)::BIGINT[]) AS hour,
             unnest(sqlc.arg(kinds)::TEXT[]) AS kind, unnest(sqlc.arg(whats)::TEXT[]) AS what,
             unnest(sqlc.arg(details)::TEXT[]) AS detail, unnest(sqlc.arg(calls)::BIGINT[]) AS calls,
             unnest(sqlc.arg(objects)::BIGINT[]) AS objects) AS t
JOIN addon_installs i ON i.iid = t.iid
ORDER BY t.iid, t.hour, t.kind, t.what, t.detail
FOR KEY SHARE OF i
ON CONFLICT (iid, hour, kind, what, detail) DO UPDATE SET calls = a.calls + EXCLUDED.calls, objects = a.objects + EXCLUDED.objects;

-- name: PruneAddonActivity :execrows
-- One batch of the sweep (v3store.Sweep), as PruneAddonIdempotency.
DELETE FROM addon_activity
WHERE hour < sqlc.arg(before)::BIGINT AND (iid, hour, kind, what, detail) IN (
  SELECT a.iid, a.hour, a.kind, a.what, a.detail FROM addon_activity a
  WHERE a.hour < sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);
