-- name: CreateAPIKey :one
INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at, expires_at, allowed_cidrs)
VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE(sqlc.arg(allowed_cidrs)::text[], '{}'))
RETURNING *;

-- name: GetAPIKeyByHash :one
SELECT * FROM api_keys WHERE hash = $1;

-- name: ListAPIKeys :many
SELECT * FROM api_keys ORDER BY id;

-- name: CountAPIKeys :one
SELECT count(*) FROM api_keys;

-- name: SetAPIKeyNetworks :one
UPDATE api_keys SET allowed_cidrs = sqlc.arg(allowed_cidrs)::text[] WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteAPIKey :execrows
DELETE FROM api_keys WHERE id = $1;

-- name: DeleteAPIKeysOf :execrows
DELETE FROM api_keys WHERE admin_id = $1;

-- name: TouchAPIKey :exec
UPDATE api_keys SET last_used_at = $1, last_ip = $2
WHERE id = $3 AND (last_used_at IS NULL OR last_used_at < $4);
