-- name: DiscardAddonKept :exec
-- Deletes what the admin does not give to the addon that installs in the place of one that was there
-- before: the KV, its annotations of subscriptions, the keys of what it gave, the refs of the account
-- handles and their key, so that the handles given out before open nothing. The row stays, with the
-- journal of what the addon sent out.
WITH kv AS (DELETE FROM addon_kv k WHERE k.addon_id = sqlc.arg(iid)),
  annotations AS (DELETE FROM addon_annotations n WHERE n.iid = sqlc.arg(iid)),
  grants AS (DELETE FROM addon_grant_keys g WHERE g.addon_id = sqlc.arg(iid)),
  refs AS (DELETE FROM addon_account_refs a WHERE a.iid = sqlc.arg(iid))
UPDATE addon_installs i SET handle_key = NULL WHERE i.iid = sqlc.arg(iid);
