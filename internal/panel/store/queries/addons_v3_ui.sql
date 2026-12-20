-- name: SaveAddonUIBundle :exec
-- The index of a bundle whose files are on disk (v3store.UIBundles.Save). One sha256 is one
-- archive and so one set of files: a bundle saved before, whose files the disk has lost
-- since, keeps its row, and its files their rows (SaveAddonUIFiles).
INSERT INTO addon_ui_bundles (iid, bundle, files, bytes, created_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (iid, bundle) DO NOTHING;

-- name: SaveAddonUIFiles :exec
-- The files of a bundle in one statement, those a sweep left of it kept.
INSERT INTO addon_ui_files (iid, bundle, path, blob, content_type)
SELECT sqlc.arg(iid)::TEXT, sqlc.arg(bundle)::TEXT, t.path, t.blob, t.content_type
FROM (SELECT unnest(sqlc.arg(paths)::TEXT[]) AS path, unnest(sqlc.arg(blobs)::TEXT[]) AS blob,
             unnest(sqlc.arg(content_types)::TEXT[]) AS content_type) AS t
ON CONFLICT (iid, bundle, path) DO NOTHING;

-- name: ListAddonUIBlobs :many
-- The files of a bundle with the count its index holds: fewer rows than that are a bundle the
-- sweep has begun to drop, which is not whole any more.
SELECT f.blob, b.files FROM addon_ui_bundles b
JOIN addon_ui_files f ON f.iid = b.iid AND f.bundle = b.bundle
WHERE b.iid = $1 AND b.bundle = $2;

-- name: GetAddonUIFile :one
SELECT blob, content_type FROM addon_ui_files WHERE iid = $1 AND bundle = $2 AND path = $3;

-- name: ReferencedAddonUIBlobs :many
-- Which of blobs a bundle refers to, by the index on blob: the sweep of the files on disk
-- deletes the others.
SELECT DISTINCT blob FROM addon_ui_files WHERE blob = ANY(sqlc.arg(blobs)::TEXT[]);

-- name: PruneAddonUIFiles :execrows
-- The files of bundles no slot of their installation's grant names, a batch at a time: the
-- bundle of a version updated from, every bundle of an installation removed (its grant goes
-- at once, §9.4). The bundles themselves go after them (PruneAddonUIBundles). A batch passes
-- over an installation whose row a transaction holds, as an approval does before it writes a
-- slot (LockAddonInstallV3), and holds the rows of the others until it ends: an approval that
-- holds the row when the batch comes to it keeps the index of the bundle it names. Any other
-- is as if after the batch, one that commits while the batch runs included (the batch reads
-- the grants by its snapshot): its handshake asks for the bundle anew (ui_bundle.have).
DELETE FROM addon_ui_files
WHERE (iid, bundle, path) IN (
  SELECT f.iid, f.bundle, f.path FROM addon_installs i
  JOIN addon_ui_bundles b ON b.iid = i.iid
  JOIN addon_ui_files f ON f.iid = b.iid AND f.bundle = b.bundle
  WHERE NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.iid = b.iid AND g.ui_bundle = b.bundle)
  LIMIT sqlc.arg(batch)::INT
  FOR SHARE OF i SKIP LOCKED);

-- name: PruneAddonUIBundles :execrows
-- Bundles no slot of the grant names whose files are gone, passing over an installation a
-- transaction holds as PruneAddonUIFiles does.
DELETE FROM addon_ui_bundles
WHERE (iid, bundle) IN (
  SELECT b.iid, b.bundle FROM addon_installs i
  JOIN addon_ui_bundles b ON b.iid = i.iid
  WHERE NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.iid = b.iid AND g.ui_bundle = b.bundle)
    AND NOT EXISTS (SELECT 1 FROM addon_ui_files f WHERE f.iid = b.iid AND f.bundle = b.bundle)
  LIMIT sqlc.arg(batch)::INT
  FOR SHARE OF i SKIP LOCKED);
