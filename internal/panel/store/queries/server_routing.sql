-- The server's routing (0096_server_routing.sql). The tables stay small (the domain caps
-- each list), so the pages and the nodes' sync read them whole and join in Go.

-- name: ListEgressOutbounds :many
SELECT * FROM egress_outbounds ORDER BY id;

-- name: GetEgressOutbound :one
SELECT * FROM egress_outbounds WHERE id = $1;

-- name: CountEgressOutbounds :one
SELECT count(*) FROM egress_outbounds;

-- name: CreateEgressOutbound :one
INSERT INTO egress_outbounds (name, type, server, port, ip_version, config_json, secret, enabled, note, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, sqlc.arg(at), sqlc.arg(at))
RETURNING *;

-- name: UpdateEgressOutbound :one
UPDATE egress_outbounds
SET name = $2, type = $3, server = $4, port = $5, ip_version = $6, config_json = $7, secret = $8, enabled = $9, note = $10, updated_at = sqlc.arg(at)
WHERE id = $1
RETURNING *;

-- name: DeleteEgressOutbound :execrows
DELETE FROM egress_outbounds WHERE id = $1;

-- name: ListEgressGroups :many
SELECT * FROM egress_groups ORDER BY id;

-- name: GetEgressGroup :one
SELECT * FROM egress_groups WHERE id = $1;

-- name: CountEgressGroups :one
SELECT count(*) FROM egress_groups;

-- name: CreateEgressGroup :one
INSERT INTO egress_groups (name, strategy, members_json, test_url, interval_sec, tolerance_ms, lb_strategy, enabled, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, sqlc.arg(at), sqlc.arg(at))
RETURNING *;

-- name: UpdateEgressGroup :one
UPDATE egress_groups
SET name = $2, strategy = $3, members_json = $4, test_url = $5, interval_sec = $6, tolerance_ms = $7, lb_strategy = $8, enabled = $9, updated_at = sqlc.arg(at)
WHERE id = $1
RETURNING *;

-- name: DeleteEgressGroup :execrows
DELETE FROM egress_groups WHERE id = $1;

-- name: ListRoutingProfiles :many
SELECT * FROM routing_profiles ORDER BY id;

-- name: GetRoutingProfile :one
SELECT * FROM routing_profiles WHERE id = $1;

-- name: CountRoutingProfiles :one
SELECT count(*) FROM routing_profiles;

-- name: CreateRoutingProfile :one
INSERT INTO routing_profiles (name, description, created_at, updated_at)
VALUES ($1, $2, sqlc.arg(at), sqlc.arg(at))
RETURNING *;

-- name: UpdateRoutingProfile :one
UPDATE routing_profiles SET name = $2, description = $3, updated_at = sqlc.arg(at)
WHERE id = $1
RETURNING *;

-- name: TouchRoutingProfile :exec
-- A change of the profile's rules or of their order is a change of the profile.
UPDATE routing_profiles SET updated_at = sqlc.arg(at) WHERE id = $1;

-- name: DeleteRoutingProfile :execrows
DELETE FROM routing_profiles WHERE id = $1;

-- name: ListRoutingRules :many
-- Every profile's rules, profile by profile in their order.
SELECT * FROM routing_rules ORDER BY profile_id, sort, id;

-- name: ListProfileRoutingRules :many
SELECT * FROM routing_rules WHERE profile_id = $1 ORDER BY sort, id;

-- name: ListProfileRoutingRuleIDs :many
SELECT id FROM routing_rules WHERE profile_id = $1 ORDER BY sort, id;

-- name: GetRoutingRule :one
SELECT * FROM routing_rules WHERE id = $1 AND profile_id = $2;

-- name: CountProfileRoutingRules :one
SELECT count(*) FROM routing_rules WHERE profile_id = $1;

-- name: CreateRoutingRule :one
-- A new rule goes last in its profile.
INSERT INTO routing_rules (profile_id, sort, enabled, name, match_json, target_kind, target_id, note, created_at, updated_at)
VALUES ($1, (SELECT COALESCE(max(r.sort), 0) + 1 FROM routing_rules r WHERE r.profile_id = $1), $2, $3, $4, $5, $6, $7, sqlc.arg(at), sqlc.arg(at))
RETURNING *;

-- name: UpdateRoutingRule :one
UPDATE routing_rules
SET enabled = $3, name = $4, match_json = $5, target_kind = $6, target_id = $7, note = $8, updated_at = sqlc.arg(at)
WHERE id = $1 AND profile_id = $2
RETURNING *;

-- name: SetRoutingRuleSort :exec
UPDATE routing_rules SET sort = $3 WHERE id = $1 AND profile_id = $2;

-- name: DeleteRoutingRule :execrows
DELETE FROM routing_rules WHERE id = $1 AND profile_id = $2;

-- name: ListNodeRoutingProfiles :many
-- Every node's profiles, node by node in their order.
SELECT * FROM node_routing_profiles ORDER BY node_id, sort, profile_id;

-- name: ListRoutingProfilesOfNode :many
SELECT * FROM node_routing_profiles WHERE node_id = $1 ORDER BY sort, profile_id;

-- name: DeleteNodeRoutingProfiles :exec
DELETE FROM node_routing_profiles WHERE node_id = $1;

-- name: AddNodeRoutingProfile :exec
INSERT INTO node_routing_profiles (node_id, profile_id, sort, enabled) VALUES ($1, $2, $3, $4);
