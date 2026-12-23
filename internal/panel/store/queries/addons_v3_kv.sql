-- name: GetAddonValues :many
-- The live values of keys in the namespace addon_id (internal/panel/addons/addonkv): the
-- addon's id of protocol 2, the installation's iid in v3. A read locks nothing.
SELECT * FROM addon_kv
WHERE addon_id = $1 AND key = ANY(sqlc.arg(keys)::TEXT[])
  AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT);

-- name: LockAddonKV :exec
-- A write that may take room in the namespace addon_id, one at a time: the quota and the keys
-- no row holds yet are checked under this lock (READ COMMITTED, addonkv.Apply).
SELECT pg_advisory_xact_lock(hashtextextended('mikan-addon-kv:' || sqlc.arg(addon_id)::TEXT, 0));

-- name: LockAddonValues :many
-- The rows of all the keys of a write at once, in key order: a batch is a few statements
-- whatever its size, and two writes over the same keys wait for each other rather than
-- deadlock. Expired rows too: a write over one carries its version on until the prune drops
-- the row.
SELECT * FROM addon_kv
WHERE addon_id = $1 AND key = ANY(sqlc.arg(keys)::TEXT[])
ORDER BY key
FOR UPDATE;

-- name: AddonKVSizeExcept :one
-- What the values of addon_id take besides those of keys, as the quota counts them: the bytes of
-- each key and value and row_bytes more a key, for its row. The expired count too: they take the
-- disk until they are deleted.
SELECT COALESCE(sum(octet_length(value) + octet_length(key) + sqlc.arg(row_bytes)::BIGINT), 0)::BIGINT AS size
FROM addon_kv
WHERE addon_id = $1 AND key <> ALL(sqlc.arg(keys)::TEXT[]);

-- name: ReclaimAddonKV :one
-- Deletes up to batch expired values of addon_id besides those of keys, for a write short of room
-- (addonkv.settle), and gives how many went and what they took, counted as AddonKVSizeExcept does.
-- A row another transaction holds, the sweep's above all, is passed over: neither waits.
WITH gone AS (
  DELETE FROM addon_kv d
  WHERE d.addon_id = $1 AND d.key IN (
    SELECT k.key FROM addon_kv k
    WHERE k.addon_id = $1 AND k.expires_at <= sqlc.arg(now)::BIGINT AND k.key <> ALL(sqlc.arg(keys)::TEXT[])
    LIMIT sqlc.arg(batch)::INT
    FOR UPDATE SKIP LOCKED)
  RETURNING octet_length(d.value) + octet_length(d.key) + sqlc.arg(row_bytes)::BIGINT AS size)
SELECT count(*) AS deleted, COALESCE(sum(size), 0)::BIGINT AS freed FROM gone;

-- name: PutAddonValues :exec
-- A write's values in one statement; expires 0: kept until deleted. The rows go in key
-- order, the order LockAddonValues takes.
INSERT INTO addon_kv (addon_id, key, value, version, expires_at, updated_at)
SELECT sqlc.arg(addon_id)::TEXT, t.key, t.value, t.version, NULLIF(t.expires, 0), sqlc.arg(updated_at)::BIGINT
FROM (SELECT unnest(sqlc.arg(keys)::TEXT[]) AS key, unnest(sqlc.arg(vals)::BYTEA[]) AS value,
             unnest(sqlc.arg(versions)::BIGINT[]) AS version, unnest(sqlc.arg(expires)::BIGINT[]) AS expires) AS t
ORDER BY t.key
ON CONFLICT (addon_id, key) DO UPDATE SET value = EXCLUDED.value, version = EXCLUDED.version,
  expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at;

-- name: DeleteAddonValues :exec
DELETE FROM addon_kv WHERE addon_id = $1 AND key = ANY(sqlc.arg(keys)::TEXT[]);

-- name: ListAddonValues :many
-- A page of the live values under prefix past the key after, in key order: at most lim rows,
-- and none whose values before it in the page take more than max_bytes. The first row past
-- that bound still comes, so the caller knows there is more without a second query. The prefix
-- is a range of the primary key, which sorts keys by bytes (0105): no character of a key comes
-- after z (addonkv.ValidKey), so each key under a prefix is below the prefix with { after it.
SELECT page.key, page.value, page.version, page.expires_at FROM (
  SELECT key, value, version, expires_at,
    sum(octet_length(value)) OVER (ORDER BY key) - octet_length(value) AS before
  FROM addon_kv
  WHERE addon_id = $1 AND key >= sqlc.arg(prefix)::TEXT AND key < sqlc.arg(prefix)::TEXT || '{' AND key > sqlc.arg(after)::TEXT
    AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)
  ORDER BY key
  LIMIT sqlc.arg(lim)::INT
) AS page
WHERE page.before <= sqlc.arg(max_bytes)::BIGINT
ORDER BY page.key;
