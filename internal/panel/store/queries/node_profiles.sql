-- name: ListNodeProfiles :many
SELECT * FROM node_profiles ORDER BY id;

-- name: GetNodeProfile :one
SELECT * FROM node_profiles WHERE id = $1;

-- name: CreateNodeProfile :one
INSERT INTO node_profiles (name, description, items, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: UpdateNodeProfile :one
UPDATE node_profiles
SET name = $2, description = $3, items = $4, updated_at = $5
WHERE id = $1
RETURNING *;

-- name: DeleteNodeProfile :execrows
DELETE FROM node_profiles WHERE id = $1;
