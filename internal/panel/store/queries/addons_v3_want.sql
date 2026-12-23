-- name: ListAddonsWanted :many
-- What the host of addons v3 is to run by the states and the grants (v3store.Installs.Wanted): every
-- installation of protocol 3 with the slots of its grant, a row a slot, current first, or one row
-- without a slot when it has no grant, as a removed one. One statement sees them all at one moment:
-- the host never gets one installation from before a change and another from after it. holder: the
-- slot gives bot:holder, so its build gets the bot token. host_stop_seen is the mark of a stop the
-- states already tell of (addon_runtime). source_id: the source it came from, 0 for none.
SELECT i.iid, i.ref, i.tier, i.source_kind, COALESCE(i.source_id, 0)::BIGINT AS source_id, i.state, COALESCE(r.host_stop_seen, '')::TEXT AS host_stop_seen,
  g.slot, COALESCE(g.asked_rev, g.rev, 0)::BIGINT AS asked_rev, g.state AS grant_state, g.digest, g.manifest_sha256, m.version,
  (g.permissions -> 'bot:holder' IS NOT NULL)::BOOLEAN AS holder
FROM addon_installs i
LEFT JOIN addon_runtime r ON r.iid = i.iid
LEFT JOIN addon_grants_v3 g ON g.iid = i.iid
LEFT JOIN addon_manifests m ON m.sha256 = g.manifest_sha256
WHERE i.protocol = 3
ORDER BY i.iid, g.slot;

-- name: GetAddonManifestBodies :many
-- The bytes of manifests as they were signed, which the host reads the runtime of a build from.
SELECT sha256, body FROM addon_manifests WHERE sha256 = ANY(sqlc.arg(manifests)::TEXT[]);
