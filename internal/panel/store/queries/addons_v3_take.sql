-- name: DropAddonBotUse :exec
-- What an installation knows by holding the bot (§8.2), as another one takes it: the updates that wait
-- for it, the messages it could name and the accounts its interactions opened. The updates of an addon of
-- protocol 2 are under no holder.
WITH updates AS (DELETE FROM addon_updates u WHERE u.holder_iid = sqlc.arg(iid)::TEXT
    OR (u.holder_iid IS NULL AND EXISTS (SELECT 1 FROM addon_grants g WHERE g.addon_id = sqlc.arg(iid)::TEXT)
      AND NOT EXISTS (SELECT 1 FROM addon_installs i WHERE i.iid = sqlc.arg(iid)::TEXT AND i.protocol = 3))),
  opened AS (DELETE FROM addon_object_access o WHERE o.iid = sqlc.arg(iid)::TEXT AND o.source = 'interaction')
DELETE FROM addon_bot_messages m WHERE m.iid = sqlc.arg(iid)::TEXT;

-- name: TakeAddonChats :many
-- The chats granted to an installation go with bot:chats (§8.9): given the scope again, it has none.
DELETE FROM addon_chat_grants WHERE iid = $1 RETURNING *;
