-- name: ListAddonMenuGrants :many
-- The addons whose pages the menu of the admin panel may name (§8.6), by iid: those that run or are
-- about to by a grant in force that has pages. The slot current alone: until an update takes over,
-- the pages are of the build before. The menu is read with every opening of the admin panel, so the
-- manifests come in one query.
SELECT i.iid, g.permissions::TEXT AS permissions, m.body
FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid AND g.slot = 'current'
JOIN addon_manifests m ON m.sha256 = g.manifest_sha256
WHERE i.protocol = 3 AND i.state IN ('pending_consent', 'installing', 'running')
  AND g.state = 'active' AND (g.dev_until IS NULL OR g.dev_until > sqlc.arg(now)::BIGINT) AND g.ui_bundle <> ''
ORDER BY i.iid;
