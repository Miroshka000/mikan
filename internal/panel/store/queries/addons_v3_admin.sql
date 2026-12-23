-- name: ListAddonInstallCards :many
-- The installations of protocol 3 as their admin sees them (v3store.Grants.Cards), or the one of iid
-- when it is given: a row a slot of the grant, current first, or one row without a slot when an
-- installation has no grant. A removed one, which only keeps its data for a while (§9.4), is not among
-- them. One statement reads the states, both slots and the manifests they were approved with at one
-- moment.
SELECT i.iid, i.ref, i.version, i.tier, i.state, i.state_reason, i.source_kind, i.source_id, i.manifest_sha256,
  i.publisher_fp, i.former_fps, i.created_at, i.updated_at, COALESCE(s.title, '')::TEXT AS source_title,
  EXISTS (SELECT 1 FROM addon_chat_grants h WHERE h.iid = i.iid AND h.revoked_at IS NULL AND h.username <> '') AS public_chats,
  g.slot, g.rev AS grant_rev, COALESCE(g.asked_rev, g.rev, 0)::BIGINT AS asked_rev, g.state AS grant_state, g.suspend_reason, g.suspended_at, g.digest AS grant_digest,
  g.manifest_sha256 AS grant_manifest_sha256, g.consent_sha256,
  COALESCE(g.permissions::TEXT, '{}')::TEXT AS permissions,
  COALESCE(g.segments::TEXT, '{}')::TEXT AS segments, g.contacts_window_days, g.denied_optional,
  COALESCE(g.inactive::TEXT, '[]')::TEXT AS inactive, g.events, g.ui_bundle, g.payment_provider, g.approved_by, g.approved_epoch, g.dev_until,
  g.approved_at, m.version AS grant_version, m.body AS grant_manifest
FROM addon_installs i
LEFT JOIN addon_sources s ON s.id = i.source_id
LEFT JOIN addon_grants_v3 g ON g.iid = i.iid
LEFT JOIN addon_manifests m ON m.sha256 = g.manifest_sha256
WHERE i.protocol = 3 AND i.state <> 'removed' AND (sqlc.narg(iid)::TEXT IS NULL OR i.iid = sqlc.narg(iid)::TEXT)
ORDER BY i.iid, g.slot;
