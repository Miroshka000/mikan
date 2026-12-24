-- name: ListAddonPredecessors :many
-- The installations whose data a version of ref by the publisher publisher_fp may take over
-- (addons/v3install, §2.6, §16.7): the addons of v1 and v2 that stopped, those of ref under another key,
-- and the pair's own one that was removed since a time, as is one of the catalog from before v3, which had
-- no key. source_key is the key that signs the index of its
-- source now, rights what the admin approved in v2 (a JSON array), and scanned that its KV is rid of the
-- panel's credentials (§16.6).
SELECT i.iid, i.ref, i.publisher_fp, i.protocol, i.version, i.source_kind, COALESCE(i.source_id, 0)::BIGINT AS source_id,
  COALESCE(i.repo_id, 0)::BIGINT AS repo_id, COALESCE(i.owner_id, 0)::BIGINT AS owner_id, (i.state = 'removed')::BOOLEAN AS removed,
  COALESCE(s.key_v3, '')::TEXT AS source_key, COALESCE(g.permissions, '[]')::TEXT AS rights,
  (i.protocol = 3 OR m.kv_scanned_at IS NOT NULL)::BOOLEAN AS scanned
FROM addon_installs i
LEFT JOIN addon_sources s ON s.id = i.source_id
LEFT JOIN addon_grants g ON g.addon_id = i.iid AND i.protocol <> 3
LEFT JOIN addon_migrations m ON m.iid = i.iid
WHERE CASE WHEN i.state = 'removed'
    THEN i.ref = sqlc.arg(ref)::TEXT AND (i.publisher_fp = sqlc.arg(publisher_fp)::TEXT OR (i.source_kind = 'catalog' AND i.protocol <> 3))
      AND i.removed_at > sqlc.arg(since)::BIGINT
    ELSE i.protocol <> 3 OR i.ref = sqlc.arg(ref)::TEXT END
ORDER BY i.iid;

-- name: ListAddonKeptSizes :many
-- How much each of iids keeps: the bytes of the keys and the values of its KV, and how many keys of the
-- days and the traffic it gave.
SELECT t.iid::TEXT AS iid,
  (SELECT COALESCE(sum(octet_length(k.value) + octet_length(k.key)), 0) FROM addon_kv k WHERE k.addon_id = t.iid)::BIGINT AS kv_bytes,
  (SELECT count(*) FROM addon_grant_keys g WHERE g.addon_id = t.iid)::BIGINT AS grant_keys
FROM unnest(sqlc.arg(iids)::TEXT[]) AS t(iid);

-- name: LockAddonPredecessor :one
-- Holds the installation whose data a version takes over until the transaction ends: whose they are is
-- judged under it, and nobody removes it meanwhile.
SELECT iid FROM addon_installs WHERE iid = $1 FOR UPDATE;

-- name: ReplaceAddonInstall :exec
-- A version takes the row of iid with all that refers to it: the KV, the key of the handles and what the
-- admin allows the addon. The keys the installation had before are another publisher's.
UPDATE addon_installs SET ref = $2, publisher_fp = $3, tier = $4, protocol = 3, version = $5, digest = $6,
  manifest_sha256 = sqlc.arg(manifest_sha256)::TEXT, source_kind = $7, source_id = $8, repo_id = sqlc.narg(repo_id),
  owner_id = sqlc.narg(owner_id), state = $9, state_reason = '', former_fps = '{}', updated_at = sqlc.arg(at)
WHERE iid = $1 AND state <> 'removed';

-- name: PutBackAddonInstall :exec
-- ReplaceAddonInstall undone for an addon of v1 or v2, which stops again.
UPDATE addon_installs SET ref = $2, publisher_fp = $3, tier = $4, protocol = $5, version = $6, digest = $7, manifest_sha256 = $8,
  source_kind = $9, source_id = $10, repo_id = sqlc.narg(repo_id), owner_id = sqlc.narg(owner_id), state = $11, state_reason = $12,
  former_fps = $13, updated_at = $14
WHERE iid = $1 AND state = 'installing';

-- name: GetAddonV2Rows :one
-- What the panel keeps of iid by protocol 1 and 2 besides its data: the rights approved, where it came
-- from, its place in the feed and the settings of an adapter.
SELECT g.version, g.permissions, g.approved_by, g.approved_at, o.source_id, c.repo, c.key AS repo_key,
  u.last_id, u.updated_at AS cursor_at, s.value AS settings
FROM (SELECT sqlc.arg(iid)::TEXT AS iid) AS a
LEFT JOIN addon_grants g ON g.addon_id = a.iid
LEFT JOIN addon_origins o ON o.addon_id = a.iid
LEFT JOIN addon_community c ON c.addon_id = a.iid
LEFT JOIN addon_cursors u ON u.addon_id = a.iid
LEFT JOIN settings s ON s.key = 'addon.' || a.iid;

-- name: DropAddonV2Rows :exec
-- An installation of v3 took the place of iid: nothing reads these any more, its source could not be
-- deleted for them, and the settings may hold a key in the open. keep_settings: they are still to be moved
-- into it.
WITH grants AS (DELETE FROM addon_grants g WHERE g.addon_id = sqlc.arg(iid)::TEXT),
  origins AS (DELETE FROM addon_origins o WHERE o.addon_id = sqlc.arg(iid)::TEXT),
  community AS (DELETE FROM addon_community c WHERE c.addon_id = sqlc.arg(iid)::TEXT),
  cursors AS (DELETE FROM addon_cursors u WHERE u.addon_id = sqlc.arg(iid)::TEXT),
  saved AS (DELETE FROM settings s WHERE s.key = 'addon.' || sqlc.arg(iid)::TEXT AND NOT sqlc.arg(keep_settings)::BOOLEAN)
UPDATE addon_migrations m SET outcome = 'replaced' WHERE m.iid = sqlc.arg(iid)::TEXT AND m.outcome = 'stopped';

-- name: PutBackAddonV2Rows :exec
-- DropAddonV2Rows undone: a row for each that was there.
WITH grants AS (
    INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at)
    SELECT sqlc.arg(iid)::TEXT, sqlc.narg(version)::TEXT, sqlc.narg(permissions)::TEXT, sqlc.narg(approved_by)::BIGINT, sqlc.narg(approved_at)::BIGINT
    WHERE sqlc.narg(version)::TEXT IS NOT NULL ON CONFLICT DO NOTHING),
  origins AS (
    INSERT INTO addon_origins (addon_id, source_id) SELECT sqlc.arg(iid)::TEXT, sqlc.narg(source_id)::BIGINT
    WHERE sqlc.narg(source_id)::BIGINT IS NOT NULL ON CONFLICT DO NOTHING),
  community AS (
    INSERT INTO addon_community (addon_id, repo, key) SELECT sqlc.arg(iid)::TEXT, sqlc.narg(repo)::TEXT, sqlc.narg(repo_key)::TEXT
    WHERE sqlc.narg(repo)::TEXT IS NOT NULL ON CONFLICT DO NOTHING),
  cursors AS (
    INSERT INTO addon_cursors (addon_id, last_id, updated_at) SELECT sqlc.arg(iid)::TEXT, sqlc.narg(last_id)::BIGINT, sqlc.narg(cursor_at)::BIGINT
    WHERE sqlc.narg(last_id)::BIGINT IS NOT NULL ON CONFLICT DO NOTHING),
  saved AS (
    INSERT INTO settings (key, value) SELECT 'addon.' || sqlc.arg(iid)::TEXT, sqlc.narg(settings)::TEXT
    WHERE sqlc.narg(settings)::TEXT IS NOT NULL ON CONFLICT DO NOTHING)
UPDATE addon_migrations m SET outcome = 'stopped' WHERE m.iid = sqlc.arg(iid)::TEXT AND m.outcome = 'replaced';

-- name: ListAddonsOfRegistryV2 :many
-- The stopped addons the panel had from the registry of v2 whose repository it does not know yet by the
-- numbers of GitHub, each with when the admin approved it.
SELECT i.iid, g.approved_at FROM addon_installs i
JOIN addon_grants g ON g.addon_id = i.iid
WHERE i.protocol <> 3 AND i.state = 'stopped' AND i.source_kind = 'registry' AND i.owner_id IS NULL
ORDER BY i.iid;

-- name: IdentifyAddonsV2 :exec
-- The repository and its owner of each of iids, 0 for an owner that is not known. A repository once told
-- is not told anew.
UPDATE addon_installs i SET repo_id = n.repo_id, owner_id = NULLIF(n.owner_id, 0)
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(repo_ids)::BIGINT[]) AS repo_id, unnest(sqlc.arg(owner_ids)::BIGINT[]) AS owner_id) AS n
WHERE i.iid = n.iid AND i.protocol <> 3 AND i.state = 'stopped' AND i.source_kind = 'registry' AND i.owner_id IS NULL
  AND (i.repo_id IS NULL OR i.repo_id = n.repo_id);
