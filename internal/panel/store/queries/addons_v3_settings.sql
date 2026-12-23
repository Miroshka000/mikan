-- name: GetAddonSettings :one
-- What the admin saved in the form of iid; no row when he has saved nothing.
SELECT * FROM addon_settings_v3 WHERE iid = $1;

-- name: GetAddonRunningSettings :one
-- What the addon of iid reads of its settings: the values saved, of rev 0 when none are, and the
-- manifest of the build in force, whose form says which of them it has. The manifest is named, not
-- read: the panel remembers what it made of it. No row for an installation without a grant: it is
-- removed, or nothing of it was approved.
SELECT g.manifest_sha256, COALESCE(s.rev, 0)::BIGINT AS rev, COALESCE(s.values::TEXT, '{}')::TEXT AS saved_values,
  COALESCE(s.verified, 'unchecked')::TEXT AS verified
FROM addon_grants_v3 g
LEFT JOIN addon_settings_v3 s ON s.iid = g.iid
WHERE g.iid = $1 AND g.slot = 'current';

-- name: PutAddonSettings :execrows
-- A save of the form of iid in place of the one before, whose rev the caller holds this one to
-- under the lock of the installation's row. That row is written with them, not only locked, and
-- none is written for an installation that is removed: a removal that comes meanwhile waits for
-- this transaction, starts over (40001) and deletes them. After a mere lock it would go on by the
-- snapshot it took before them and leave them behind.
WITH install AS (
  UPDATE addon_installs SET updated_at = sqlc.arg(at)::BIGINT
  WHERE iid = sqlc.arg(iid)::TEXT AND protocol = 3 AND state <> 'removed'
  RETURNING iid)
INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, problems, updated_by, updated_at)
SELECT install.iid, sqlc.arg(rev), sqlc.arg(saved_values)::TEXT::JSONB, sqlc.arg(grant_rev), sqlc.arg(verified),
  sqlc.arg(problems)::TEXT::JSONB, sqlc.narg(updated_by)::BIGINT, sqlc.arg(at)::BIGINT
FROM install
ON CONFLICT (iid) DO UPDATE SET rev = EXCLUDED.rev, values = EXCLUDED.values, grant_rev = EXCLUDED.grant_rev,
  verified = EXCLUDED.verified, problems = EXCLUDED.problems, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at;

-- name: ListMissingPanelObjects :many
-- Those of the objects of the panel, given as pairs of kinds and ids, that are not there: a form
-- with a picker of objects (x-mikan-ref, §3.3) keeps the ids of those that are. A chat is one granted
-- to iid (§8.9). A kind the panel has no such objects of is missing whatever the id.
SELECT r.kind::TEXT AS kind, r.id::BIGINT AS id
FROM (SELECT unnest(sqlc.arg(kinds)::TEXT[]) AS kind, unnest(sqlc.arg(ids)::BIGINT[]) AS id) AS r
WHERE NOT CASE r.kind
  WHEN 'tariff' THEN EXISTS (SELECT 1 FROM tariffs t WHERE t.id = r.id)
  WHEN 'group' THEN EXISTS (SELECT 1 FROM user_groups g WHERE g.id = r.id)
  WHEN 'folder' THEN EXISTS (SELECT 1 FROM user_folders f WHERE f.id = r.id)
  WHEN 'node' THEN EXISTS (SELECT 1 FROM nodes n WHERE n.id = r.id)
  WHEN 'inbound' THEN EXISTS (SELECT 1 FROM inbounds i WHERE i.id = r.id)
  WHEN 'chat' THEN EXISTS (SELECT 1 FROM addon_chat_grants h WHERE h.iid = sqlc.arg(iid) AND h.chat_id = r.id AND h.revoked_at IS NULL)
  ELSE false END;
