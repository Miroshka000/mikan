-- The server's routing (0096_server_routing.sql). The tables stay small (the domain caps
-- each list), so the pages and the nodes' sync read them whole and join in Go.

-- name: ListEgressOutbounds :many
SELECT * FROM egress_outbounds ORDER BY id;

-- name: GetEgressOutbound :one
SELECT * FROM egress_outbounds WHERE id = $1;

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

-- name: ListNodeRoutingRules :many
-- The enabled rules of node id's enabled profiles, profile by profile in the node's order:
-- what the node runs, read without the other nodes' rules.
SELECT r.* FROM routing_rules r
JOIN node_routing_profiles np ON np.profile_id = r.profile_id
WHERE np.node_id = $1 AND np.enabled AND r.enabled
ORDER BY np.sort, np.profile_id, r.sort, r.id;

-- name: ListRoutingRuleTargets :many
-- The nodes and groups the enabled rules of every node's enabled profiles send traffic to,
-- node by node: the routing's ways through other nodes, without the rules' matches.
SELECT np.node_id, r.id AS rule_id, r.target_kind, r.target_id::bigint AS target_id
FROM node_routing_profiles np
JOIN routing_rules r ON r.profile_id = np.profile_id
WHERE np.enabled AND r.enabled AND r.target_kind IN ('node', 'group')
ORDER BY np.node_id, np.sort, r.sort, r.id;

-- name: ListTransitRuleTargets :many
-- ListRoutingRuleTargets of the nodes whose relay takes their rules (node_relays.rules), with
-- the rules' matches: domain.TransitRule keeps those that take the traffic of other nodes.
SELECT np.node_id, r.id AS rule_id, r.target_kind, r.target_id::bigint AS target_id, r.match_json
FROM node_routing_profiles np
JOIN node_relays nr ON nr.node_id = np.node_id
JOIN routing_rules r ON r.profile_id = np.profile_id
WHERE nr.rules <> 0 AND np.enabled AND r.enabled AND r.target_kind IN ('node', 'group')
ORDER BY np.node_id, np.sort, r.sort, r.id;

-- name: ListRoutingRulesNaming :many
-- The rules whose target is kind id, with their profiles' names: what still names a node, an
-- external proxy or a group.
SELECT r.id, r.sort, r.name, p.name AS profile_name
FROM routing_rules r
JOIN routing_profiles p ON p.id = r.profile_id
WHERE r.target_kind = sqlc.arg(kind) AND r.target_id = sqlc.arg(target_id)::bigint
ORDER BY r.profile_id, r.sort, r.id;

-- name: RenumberProfileRoutingRules :exec
-- The profile's rules numbered 1, 2, … in their order again, after one of them went.
UPDATE routing_rules r SET sort = o.n
FROM (SELECT x.id, row_number() OVER (ORDER BY x.sort, x.id) AS n FROM routing_rules x WHERE x.profile_id = $1) o
WHERE r.id = o.id AND r.sort <> o.n;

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

-- name: DropRoutingRuleInbounds :many
-- Takes the inbounds of ids, which are going, out of every rule whose match names them. A
-- rule left with none is switched off and loses the list: an empty one would match every
-- inbound. The profiles of the rules changed are changed too; the rules come back.
WITH kept AS (
  SELECT r.id, COALESCE(jsonb_agg(e.v ORDER BY e.n) FILTER (WHERE NOT e.v::bigint = ANY(sqlc.arg(ids)::bigint[])), '[]'::jsonb) AS ids
  FROM routing_rules r
  CROSS JOIN LATERAL jsonb_array_elements(r.match_json::jsonb -> 'inbound_ids') WITH ORDINALITY AS e(v, n)
  WHERE jsonb_typeof(r.match_json::jsonb -> 'inbound_ids') = 'array'
  GROUP BY r.id
  HAVING bool_or(e.v::bigint = ANY(sqlc.arg(ids)::bigint[]))
), changed AS (
  UPDATE routing_rules r
  SET match_json = (CASE WHEN k.ids = '[]'::jsonb THEN r.match_json::jsonb - 'inbound_ids'
                         ELSE jsonb_set(r.match_json::jsonb, '{inbound_ids}', k.ids) END)::text,
      enabled = r.enabled AND k.ids <> '[]'::jsonb,
      updated_at = sqlc.arg(at)
  FROM kept k
  WHERE r.id = k.id
  RETURNING r.id, r.profile_id
), touched AS (
  UPDATE routing_profiles p SET updated_at = sqlc.arg(at) WHERE p.id IN (SELECT c.profile_id FROM changed c)
)
SELECT c.id FROM changed c ORDER BY c.id;

-- name: ListNodeRoutingProfiles :many
-- Every node's profiles, node by node in their order.
SELECT * FROM node_routing_profiles ORDER BY node_id, sort, profile_id;

-- name: ListRoutingProfilesOfNode :many
SELECT * FROM node_routing_profiles WHERE node_id = $1 ORDER BY sort, profile_id;

-- name: DeleteNodeRoutingProfiles :exec
DELETE FROM node_routing_profiles WHERE node_id = $1;

-- name: AddNodeRoutingProfiles :exec
-- The node's profiles at once, in the order of the arrays.
INSERT INTO node_routing_profiles (node_id, profile_id, sort, enabled)
SELECT sqlc.arg(node_id)::bigint, unnest(sqlc.arg(profile_ids)::bigint[]), unnest(sqlc.arg(sorts)::bigint[]), unnest(sqlc.arg(enabled)::boolean[]);

-- name: ListRoutingProfileNodes :many
-- The nodes profile id is assigned to, with their names.
SELECT np.node_id, np.enabled, n.name
FROM node_routing_profiles np
JOIN nodes n ON n.id = np.node_id
WHERE np.profile_id = $1
ORDER BY np.node_id;

-- name: ListInboundIDs :many
-- The inbounds of ids that exist, which a rule may name.
SELECT id FROM inbounds WHERE id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY id;
