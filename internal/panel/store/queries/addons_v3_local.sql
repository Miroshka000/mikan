-- name: RemovedAddonOfPair :one
-- The removed installation of the pair that is kept since a time still: its data wait for the pair
-- to install again (§9.4). An official addon has one under any key, as LockAddonInstallOfPair finds it.
SELECT iid FROM addon_installs
WHERE ref = sqlc.arg(ref) AND (publisher_fp = sqlc.arg(publisher_fp) OR (sqlc.arg(official)::BOOLEAN AND protocol = 3))
  AND state = 'removed' AND removed_at > sqlc.arg(since)::BIGINT
ORDER BY publisher_fp <> sqlc.arg(publisher_fp), iid
LIMIT 1;

-- name: DiscardAddonKept :exec
-- Deletes what a removed installation left behind for its 30 days: the KV, the refs of the account
-- handles and their key, so that the handles given out before open nothing. The row stays, with the
-- journal of what the addon sent out.
WITH kv AS (DELETE FROM addon_kv k WHERE k.addon_id = sqlc.arg(iid)),
  refs AS (DELETE FROM addon_account_refs a WHERE a.iid = sqlc.arg(iid))
UPDATE addon_installs i SET handle_key = NULL WHERE i.iid = sqlc.arg(iid);
