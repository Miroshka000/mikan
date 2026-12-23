-- name: PutAddonSecrets :execrows
-- Secrets of an installation, each over the value it had, in one statement: none is written for
-- an installation that is removed or of another protocol, and the count is then 0. The row of
-- the installation is written with them, not only locked: a removal that comes meanwhile waits
-- for this transaction, starts over (40001) and deletes them. After a mere lock it would go on
-- by the snapshot it took before them and leave them behind.
WITH install AS (
  UPDATE addon_installs SET updated_at = sqlc.arg(set_at)::BIGINT
  WHERE iid = sqlc.arg(iid)::TEXT AND protocol = 3 AND state <> 'removed'
  RETURNING iid)
INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, terms, set_at, set_by)
SELECT install.iid, t.name, t.key_id, t.nonce, t.ciphertext, t.terms, sqlc.arg(set_at)::BIGINT, sqlc.narg(set_by)::BIGINT
FROM install
CROSS JOIN (SELECT unnest(sqlc.arg(names)::TEXT[]) AS name, unnest(sqlc.arg(key_ids)::TEXT[]) AS key_id,
                   unnest(sqlc.arg(nonces)::BYTEA[]) AS nonce, unnest(sqlc.arg(ciphertexts)::BYTEA[]) AS ciphertext,
                   unnest(sqlc.arg(terms)::TEXT[]) AS terms) AS t
ON CONFLICT (iid, name) DO UPDATE SET key_id = EXCLUDED.key_id, nonce = EXCLUDED.nonce, ciphertext = EXCLUDED.ciphertext,
  terms = EXCLUDED.terms, set_at = EXCLUDED.set_at, set_by = EXCLUDED.set_by;

-- name: DeleteAddonSecrets :many
-- The names it gives back are those that had a value: of the others there is nothing to tell.
DELETE FROM addon_secrets WHERE iid = $1 AND name = ANY(sqlc.arg(names)::TEXT[]) RETURNING name;

-- name: ListAddonSecrets :many
SELECT name, key_id, nonce, ciphertext, terms, set_at FROM addon_secrets
WHERE iid = $1 AND name = ANY(sqlc.arg(names)::TEXT[]);

-- name: ListAddonSecretsOfInstalls :many
-- The secrets of several installations, for what a list of them tells of each.
SELECT iid, name, key_id, nonce, ciphertext, terms, set_at FROM addon_secrets WHERE iid = ANY(sqlc.arg(iids)::TEXT[]);

-- name: ListAddonSecretTerms :many
SELECT name, terms FROM addon_secrets WHERE iid = $1 ORDER BY name;

-- name: SetAddonSecretTerms :exec
-- The terms the admin agreed to for values he entered before.
UPDATE addon_secrets s SET terms = t.terms
FROM (SELECT unnest(sqlc.arg(names)::TEXT[]) AS name, unnest(sqlc.arg(terms)::TEXT[]) AS terms) AS t
WHERE s.iid = sqlc.arg(iid) AND s.name = t.name;

-- name: CountAddonSecretsOfOtherKeys :many
-- How many secrets of each installation a key other than key_id encrypted, and all of them when
-- it is empty, as for a panel without a key: what the panel cannot read, asked once as it
-- starts. Two ranges rather than <>, which no index answers: a panel whose key encrypted them
-- all reads no row.
SELECT iid, count(*) AS secrets FROM addon_secrets
WHERE key_id < sqlc.arg(key_id)::TEXT OR key_id > sqlc.arg(key_id)::TEXT
GROUP BY iid ORDER BY iid;

-- name: ListAddonSecretManifests :many
-- A page of the sweep of secrets (v3store.Sweep): the installations past the iid after that did
-- not change since before (a removed one may have) and have a secret last written before, lim of
-- them, the names of those secrets and the manifests that may declare them, a row each: of both
-- slots of the grant, and the installation's own, which an installation without a grant has alone.
-- A removed one has none, and its row no body.
SELECT s.iid, s.names, COALESCE(m.sha256, '')::TEXT AS sha256, m.body
FROM (SELECT x.iid, array_agg(x.name)::TEXT[] AS names FROM addon_secrets x
      JOIN addon_installs c ON c.iid = x.iid AND (c.state = 'removed' OR c.updated_at <= sqlc.arg(before)::BIGINT)
      WHERE x.iid > sqlc.arg(after)::TEXT AND x.set_at <= sqlc.arg(before)::BIGINT
      GROUP BY x.iid ORDER BY x.iid LIMIT sqlc.arg(lim)::INT) AS s
LEFT JOIN LATERAL (
  SELECT i.manifest_sha256 AS sha256 FROM addon_installs i WHERE i.iid = s.iid AND i.state <> 'removed'
  UNION
  SELECT g.manifest_sha256 FROM addon_grants_v3 g WHERE g.iid = s.iid) AS d ON TRUE
LEFT JOIN addon_manifests m ON m.sha256 = d.sha256
ORDER BY s.iid;

-- name: DeleteUndeclaredAddonSecrets :execrows
-- The secrets a page of the sweep found declared by none of its manifests (seen), as pairs of
-- iids and names. One written since stays, and so do those of an installation whose grant names
-- a manifest the page did not read: an update approved meanwhile may declare them.
DELETE FROM addon_secrets s
USING (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(names)::TEXT[]) AS name) AS u
WHERE s.iid = u.iid AND s.name = u.name AND s.set_at <= sqlc.arg(before)::BIGINT
  AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.iid = s.iid AND g.manifest_sha256 <> ALL(sqlc.arg(seen)::TEXT[]));
