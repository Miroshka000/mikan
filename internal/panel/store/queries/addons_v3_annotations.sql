-- name: ListAddonAnnotations :many
-- What the installation put on a subscription, its own alone (users:annotate).
SELECT key, value FROM addon_annotations WHERE iid = $1 AND user_id = $2 ORDER BY key;

-- name: DropAddonAnnotationsExcept :exec
DELETE FROM addon_annotations WHERE iid = $1 AND user_id = $2 AND key <> ALL(sqlc.arg(keys)::TEXT[]);

-- name: PutAddonAnnotations :exec
INSERT INTO addon_annotations (iid, user_id, key, value, updated_at)
SELECT sqlc.arg(iid)::TEXT, sqlc.arg(user_id)::BIGINT, t.key, t.value, sqlc.arg(at)::BIGINT
FROM (SELECT unnest(sqlc.arg(keys)::TEXT[]) AS key, unnest(sqlc.arg(vals)::TEXT[]) AS value) AS t
ON CONFLICT (iid, user_id, key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at
WHERE addon_annotations.value <> EXCLUDED.value;
