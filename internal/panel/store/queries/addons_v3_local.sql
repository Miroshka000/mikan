-- name: RemovedAddonOfPair :one
-- The removed installation of the pair that is kept since a time still: its data wait for the pair
-- to install again (§9.4).
SELECT iid FROM addon_installs
WHERE ref = $1 AND publisher_fp = $2 AND state = 'removed' AND removed_at > sqlc.arg(since)::BIGINT;

-- name: DiscardAddonKept :exec
-- Deletes what a removed installation left behind for its 30 days: the KV, its annotations of
-- subscriptions, the refs of the account handles and their key, so that the handles given out before
-- open nothing. The row stays, with the
-- journal of what the addon sent out.
WITH kv AS (DELETE FROM addon_kv k WHERE k.addon_id = sqlc.arg(iid)),
  annotations AS (DELETE FROM addon_annotations n WHERE n.iid = sqlc.arg(iid)),
  refs AS (DELETE FROM addon_account_refs a WHERE a.iid = sqlc.arg(iid))
UPDATE addon_installs i SET handle_key = NULL WHERE i.iid = sqlc.arg(iid);
