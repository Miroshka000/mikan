-- name: GetAddonKVScan :one
-- How far the KV of iid, an addon of v1 or v2, is with the search for the panel's credentials
-- (addons/v3migrate): done already, or the namespace is an installation's of protocol 3. An id gets
-- one of those only with its KV searched or empty (TakenAddonIIDs).
SELECT (m.kv_scanned_at IS NOT NULL)::BOOLEAN AS done,
  EXISTS (SELECT 1 FROM addon_installs i WHERE i.iid = m.iid AND i.protocol = 3)::BOOLEAN AS v3
FROM addon_migrations m WHERE m.iid = $1;

-- name: ListAddonKVToScan :many
-- The next rows of addon_id past the key after, in key order, the expired too: at most lim, and
-- none whose values before it in the page take more than max_bytes. The first always comes.
SELECT page.key, page.value, page.version FROM (
  SELECT key, value, version,
    sum(octet_length(value)) OVER (ORDER BY key) - octet_length(value) AS before
  FROM addon_kv
  WHERE addon_id = $1 AND key > sqlc.arg(after)::TEXT
  ORDER BY key
  LIMIT sqlc.arg(lim)::INT
) AS page
WHERE page.before <= sqlc.arg(max_bytes)::BIGINT
ORDER BY page.key;

-- name: CleanAddonKV :execrows
-- The rows of a page with the credentials taken out of their keys and values, each only while it is
-- of the version it was read at, and none once an installation of protocol 3 has the namespace.
-- When a value was written since, fewer rows change than were asked for.
UPDATE addon_kv k SET key = c.clean_key, value = c.value, version = c.next_version, updated_at = sqlc.arg(now)::BIGINT
FROM (SELECT unnest(sqlc.arg(keys)::TEXT[]) AS key, unnest(sqlc.arg(versions)::BIGINT[]) AS version,
             unnest(sqlc.arg(clean_keys)::TEXT[]) AS clean_key, unnest(sqlc.arg(vals)::BYTEA[]) AS value,
             unnest(sqlc.arg(next_versions)::BIGINT[]) AS next_version) AS c
WHERE k.addon_id = sqlc.arg(addon_id)::TEXT AND k.key = c.key AND k.version = c.version
  AND NOT EXISTS (SELECT 1 FROM addon_installs i WHERE i.iid = k.addon_id AND i.protocol = 3);

-- name: AddFoundCredentials :exec
-- Adds what was taken out of the data of iid to what was found there before. hashes are the keys of
-- the API by their sha256, empty for another credential. A key that is not in api_keys was revoked: all
-- such are one row, with nothing to decide, as for one that has expired. A key found is locked
-- against a deletion under this statement, which the foreign key would refuse.
WITH keys AS (
  SELECT id, name, prefix, hash, scope, expires_at FROM api_keys
  WHERE hash = ANY(sqlc.arg(hashes)::TEXT[])
  FOR KEY SHARE
), found AS (
  SELECT r.kind, COALESCE(k.prefix, '') AS prefix, min(k.id) AS key_id, sum(r.times)::INT AS times
  FROM (SELECT unnest(sqlc.arg(kinds)::TEXT[]) AS kind, unnest(sqlc.arg(hashes)::TEXT[]) AS hash,
               unnest(sqlc.arg(counts)::BIGINT[]) AS times) AS r
  LEFT JOIN keys k ON k.hash = r.hash
  GROUP BY r.kind, COALESCE(k.prefix, '')
)
INSERT INTO addon_found_credentials AS f
  (iid, source, kind, key_prefix, key_name, key_scope, api_key_id, count, decision, found_at)
SELECT sqlc.arg(iid)::TEXT, sqlc.arg(source)::TEXT, n.kind, n.prefix, COALESCE(k.name, ''), COALESCE(k.scope, ''), k.id, n.times,
  CASE WHEN k.id IS NULL OR k.expires_at <= sqlc.arg(now)::BIGINT THEN '' ELSE 'pending' END, sqlc.arg(now)::BIGINT
FROM found n LEFT JOIN keys k ON k.id = n.key_id
ON CONFLICT (iid, source, kind, key_prefix) DO UPDATE SET count = f.count + EXCLUDED.count;

-- name: FinishAddonKVScan :execrows
UPDATE addon_migrations SET kv_scanned_at = sqlc.arg(now)::BIGINT WHERE iid = $1 AND kv_scanned_at IS NULL;

-- name: CountFoundCredentials :many
-- What was found in the data of iid by kind, for its line of the journal.
SELECT kind, sum(count)::BIGINT AS count FROM addon_found_credentials
WHERE iid = $1 AND source = $2
GROUP BY kind;

-- name: HadThirdPartyAddon :one
-- Whether an addon of v1 or v2 was anybody's but mikan's. One that could not be stopped yet has no
-- installation to tell by: a plan names a version after the move for mikan's own alone.
SELECT EXISTS (
  SELECT 1 FROM addon_migrations m LEFT JOIN addon_installs i ON i.iid = m.iid
  WHERE i.tier <> 'official' OR (i.iid IS NULL AND m.outcome = 'failed' AND m.to_version = ''));

-- name: AddKeysFoundByAddress :execrows
-- The keys of the API an addon may have used, by the address (source address, of no iid): those found
-- in no addon's data and not listed yet. There is nothing the admin has to decide on them.
INSERT INTO addon_found_credentials (iid, source, kind, key_prefix, key_name, key_scope, api_key_id, count, found_at)
SELECT '', 'address', sqlc.arg(kind)::TEXT, k.prefix, k.name, k.scope, k.id, 1, sqlc.arg(now)::BIGINT
FROM (SELECT id, prefix, name, scope FROM api_keys WHERE id = ANY(sqlc.arg(ids)::BIGINT[]) FOR KEY SHARE) AS k
WHERE NOT EXISTS (SELECT 1 FROM addon_found_credentials f WHERE f.api_key_id = k.id)
ON CONFLICT DO NOTHING;
