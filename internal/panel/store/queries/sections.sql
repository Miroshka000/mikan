-- name: ListServerSections :many
SELECT * FROM server_sections ORDER BY sort, id;

-- name: GetServerSection :one
SELECT * FROM server_sections WHERE id = $1;

-- name: CreateServerSection :one
-- A new section goes last.
INSERT INTO server_sections (name, prefix, sort, created_at)
VALUES ($1, $2, (SELECT COALESCE(MAX(sort), 0) + 1 FROM server_sections), $3)
RETURNING *;

-- name: UpdateServerSection :one
UPDATE server_sections SET name = $1, prefix = $2 WHERE id = $3 RETURNING *;

-- name: SetServerSectionSort :exec
UPDATE server_sections SET sort = $1 WHERE id = $2;

-- name: LockServerSections :many
-- The sections, kept from being deleted until the transaction ends: a server given one of
-- them cannot meet a section that is gone. In id order, as every writer takes them.
SELECT id FROM server_sections WHERE id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY id FOR KEY SHARE;

-- name: LockServerSectionForDelete :one
SELECT id FROM server_sections WHERE id = $1 FOR UPDATE;

-- name: CountSectionHosts :one
SELECT count(*) FROM inbound_hosts WHERE section_id = sqlc.arg(id)::bigint;

-- name: DeleteServerSection :execrows
-- Its servers go back to none: the foreign key sets their section_id to NULL.
DELETE FROM server_sections WHERE id = $1;
