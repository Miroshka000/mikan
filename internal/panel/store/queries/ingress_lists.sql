-- name: ListIngressLists :many
SELECT * FROM ingress_lists ORDER BY id;

-- name: GetIngressList :one
SELECT * FROM ingress_lists WHERE id = $1;

-- name: CountIngressLists :one
SELECT count(*) FROM ingress_lists;

-- name: CreateIngressList :one
INSERT INTO ingress_lists (name, url, enabled, created_at)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: UpdateIngressList :one
UPDATE ingress_lists SET name = $2, url = $3, enabled = $4 WHERE id = $1
RETURNING *;

-- name: ResetIngressList :exec
-- A list given another address starts again: what came from the old one is not its own.
UPDATE ingress_lists
SET network_count = 0, skipped = 0, sha256 = '', fetched_at = 0, checked_at = 0, last_error = '', response_code = 0
WHERE id = $1;

-- name: DeleteIngressList :one
DELETE FROM ingress_lists WHERE id = $1
RETURNING *;

-- name: DeleteIngressListNetworks :exec
DELETE FROM ingress_list_networks WHERE list_id = $1;

-- name: StoreIngressList :one
-- A good download: its networks are in ingress_list_networks (SetIngressListNetworks).
UPDATE ingress_lists
SET network_count = $2, skipped = $3, sha256 = $4, fetched_at = sqlc.arg(at), checked_at = sqlc.arg(at), last_error = '', response_code = $5
WHERE id = $1
RETURNING *;

-- name: SetIngressListNetworks :exec
INSERT INTO ingress_list_networks (list_id, networks) VALUES ($1, $2)
ON CONFLICT (list_id) DO UPDATE SET networks = EXCLUDED.networks;

-- name: FailIngressList :one
-- A failed attempt: the last good download stays in force.
UPDATE ingress_lists SET checked_at = $2, last_error = $3, response_code = $4 WHERE id = $1
RETURNING *;

-- name: CountIngressListNetworks :one
-- The networks the enabled lists hold, but for one list (0 counts them all).
SELECT COALESCE(sum(network_count), 0)::BIGINT FROM ingress_lists WHERE enabled AND id <> sqlc.arg(except_id);

-- name: LockIngressListsTotal :exec
-- What the enabled lists refuse together is checked and written under this lock: two lists
-- downloaded or turned on at once would each pass against the other's old networks.
SELECT pg_advisory_xact_lock(hashtextextended('mikan-ingress-lists-total', 0));

-- name: ListOtherEnabledIngressNetworks :many
-- The networks of the enabled lists but one (0 takes them all), as their good downloads keep them.
SELECT n.networks FROM ingress_list_networks n JOIN ingress_lists l ON l.id = n.list_id
WHERE l.enabled AND l.id <> sqlc.arg(except_id) ORDER BY l.id;

-- name: ListAppliedIngressLists :many
-- What the nodes' snapshot merges: the enabled lists that have a good download.
SELECT id, sha256 FROM ingress_lists WHERE enabled AND sha256 <> '' ORDER BY id;

-- name: GetIngressListNetworks :one
SELECT networks FROM ingress_list_networks WHERE list_id = $1;

-- name: AnyIngressListEnabled :one
SELECT EXISTS (SELECT 1 FROM ingress_lists WHERE enabled);

-- name: ListIngressListNames :many
SELECT * FROM ingress_list_names ORDER BY name, addr;

-- name: ClearIngressListNames :exec
DELETE FROM ingress_list_names;

-- name: AddIngressListNames :exec
-- names and addrs pair up: the name of each address.
INSERT INTO ingress_list_names (name, addr)
SELECT unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(addrs)::text[]);
