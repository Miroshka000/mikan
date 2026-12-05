-- name: ListSubSnippets :many
SELECT * FROM sub_snippets ORDER BY core, name, id;

-- name: GetSubSnippet :one
SELECT * FROM sub_snippets WHERE id = $1;

-- name: GetSubSnippetBySlug :one
SELECT * FROM sub_snippets WHERE slug = $1;

-- name: CreateSubSnippet :one
INSERT INTO sub_snippets (slug, name, core, description, body, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: UpdateSubSnippet :one
UPDATE sub_snippets
SET slug = $2, name = $3, core = $4, description = $5, body = $6, updated_at = $7
WHERE id = $1
RETURNING *;

-- name: DeleteSubSnippet :execrows
DELETE FROM sub_snippets WHERE id = $1;
