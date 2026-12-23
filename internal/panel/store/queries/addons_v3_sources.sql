-- name: AddAddonSourceV3 :one
-- A source of addons added by its index of protocol 3 (internal/panel/addons/v3index): nothing of
-- protocol 2 is read from it.
INSERT INTO addon_sources (url, title, format, key_v3, seq, added_by, added_at, fetched_at)
VALUES ($1, $2, 3, $3, $4, $5, $6, $7)
RETURNING *;

-- name: PinAddonSourceV3 :execrows
-- Pins the key the source's index of protocol 3 is signed with. Its count of seq starts anew.
-- 0 rows: the source is gone, or another key than was has been pinned since.
UPDATE addon_sources SET format = 3, key_v3 = sqlc.arg(key_v3), seq = 0
WHERE id = $1 AND key_v3 = sqlc.arg(was);

-- name: RaiseAddonSourceSeq :exec
-- The newest index taken of the key; never back.
UPDATE addon_sources SET seq = sqlc.arg(seq) WHERE id = $1 AND key_v3 = sqlc.arg(key_v3) AND seq < sqlc.arg(seq);

-- name: ListAddonSourceInstalls :many
-- The installations that hold their source: a removed one lets it go.
SELECT source_id::BIGINT AS source_id, iid FROM addon_installs
WHERE source_id IS NOT NULL AND state <> 'removed' ORDER BY iid;
