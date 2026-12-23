-- name: ListAddonEgressGrants :many
-- What the policy of egress is made of (egresspolicy), of those of iids that may go out by their
-- state: every slot of their grants, as which of them the host runs is its own to say, with the
-- settings the admin saved and the day's limit he set. The state running covers degraded, which is never stored. body is the
-- manifest of the slot, empty for one the caller has among known: a manifest does not change under
-- its sha256.
SELECT i.iid, i.tier, i.egress_mib_per_day, g.slot, g.state AS grant_state, g.digest, g.manifest_sha256, g.approved_epoch, g.dev_until,
  COALESCE(s.values::TEXT, '{}')::TEXT AS saved_values,
  (CASE WHEN m.sha256 = ANY(sqlc.arg(known)::TEXT[]) THEN ''::BYTEA ELSE m.body END)::BYTEA AS body
FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid
JOIN addon_manifests m ON m.sha256 = g.manifest_sha256
LEFT JOIN addon_settings_v3 s ON s.iid = i.iid
WHERE i.iid = ANY(sqlc.arg(iids)::TEXT[]) AND i.protocol = 3 AND i.state IN ('installing', 'running', 'pending_consent')
ORDER BY i.iid, g.slot;

-- name: ListNodeAddresses :many
-- By what the nodes are reached, the disabled ones too: no addon goes to any of them.
SELECT id, address, public_host, domain, ipv6_host, ipv6_detected FROM nodes ORDER BY id;
