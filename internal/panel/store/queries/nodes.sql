-- name: ListNodes :many
SELECT * FROM nodes ORDER BY sort, id;

-- name: GetNode :one
SELECT * FROM nodes WHERE id = $1;

-- A new node goes last in the subscription.
-- name: CreateNode :one
INSERT INTO nodes (name, address, public_host, domain, cert_sha256, enabled, created_at, updated_at, sort)
VALUES ($1, $2, $3, $4, $5, 1, $6, $7, (SELECT COALESCE(MAX(sort), 0) + 1 FROM nodes))
RETURNING *;

-- name: SetNodeSort :exec
UPDATE nodes SET sort = $1 WHERE id = $2;

-- name: UpdateNode :one
UPDATE nodes SET name = $1, address = $2, public_host = $3, domain = $4, public_name = $5, enabled = $6, updated_at = $7 WHERE id = $8 RETURNING *;

-- name: SetNodeShaping :exec
UPDATE nodes SET fair_share = $1, channel_mbps = $2, updated_at = $3 WHERE id = $4;

-- name: SetNodeHTTPRedirect :exec
UPDATE nodes SET http_redirect = $1, updated_at = $2 WHERE id = $3;

-- name: SetNodeSNIRouter :exec
UPDATE nodes SET sni_router = $1, updated_at = $2 WHERE id = $3;

-- name: SetNodeSNIByKey :exec
UPDATE nodes SET sni_by_key = $1, updated_at = $2 WHERE id = $3;

-- name: SetNodeFrontPage :exec
UPDATE nodes SET front_page = $1, updated_at = $2 WHERE id = $3;

-- name: SetNodeNoAuto :exec
UPDATE nodes SET no_auto = $1, updated_at = $2 WHERE id = $3;

-- name: SetNodeTags :exec
UPDATE nodes SET tags = $1 WHERE id = $2;

-- name: SetNodeBilling :exec
UPDATE nodes SET billing_provider = $1, pay_day = $2, pay_months = $3, remind_days = $4,
  traffic_limit = $5, reset_day = $6, traffic_alert = $7, updated_at = $8 WHERE id = $9;

-- name: SetNodeAPILockdown :exec
UPDATE nodes SET api_lockdown = $1, api_allow = $2, updated_at = $3 WHERE id = $4;

-- name: SetNodeOwnPorts :exec
UPDATE nodes SET own_ports = $1, updated_at = $2 WHERE id = $3;

-- name: SetNodeCert :exec
UPDATE nodes SET cert_sha256 = $1, updated_at = $2 WHERE id = $3;

-- name: SetNodeMode :exec
UPDATE nodes SET mode = $1, updated_at = $2 WHERE id = $3;

-- name: DeleteNode :exec
DELETE FROM nodes WHERE id = $1 AND id != 1;

-- name: SetNodeNetwork :exec
UPDATE nodes SET ipv6_host = $1, egress_ip_version = $2, country = $3, updated_at = $4 WHERE id = $5;

-- The node's own site on loopback gets its port once: a second panel that picked another
-- one at the same moment gets no row back and reads the one that won.
-- name: ClaimSelfStealPort :one
UPDATE nodes SET self_steal_port = $1 WHERE id = $2 AND self_steal_port = 0 RETURNING self_steal_port;

-- What the node said of its IPv6 last, written only when it changed.
-- name: SetNodeIPv6Seen :exec
UPDATE nodes SET ipv6_detected = $1, ipv6_ok = $2 WHERE id = $3 AND (ipv6_detected <> $1 OR ipv6_ok <> $2);

-- name: SetNodesEnabled :many
UPDATE nodes SET enabled = sqlc.arg(enabled), updated_at = sqlc.arg(updated_at) WHERE id = ANY(sqlc.arg(ids)::bigint[])
RETURNING id;
