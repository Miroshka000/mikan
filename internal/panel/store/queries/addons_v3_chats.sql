-- name: PutAddonChatGrant :exec
-- The admin grants iid a chat, or one of its topics, by what Telegram says of it now (§8.9). A chat
-- granted before, or taken back by the panel, is granted anew.
INSERT INTO addon_chat_grants (iid, chat_id, thread_id, type, title, username, members, granted_by, granted_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (iid, chat_id, thread_id) DO UPDATE SET type = EXCLUDED.type, title = EXCLUDED.title, username = EXCLUDED.username,
  members = EXCLUDED.members, granted_by = EXCLUDED.granted_by, granted_at = EXCLUDED.granted_at, revoked_at = NULL, revoke_reason = '';

-- name: ListAddonChatGrants :many
-- The chats of an installation, those the panel took back among them, the latest first.
SELECT chat_id, thread_id, type, title, username, members, granted_at, revoked_at, revoke_reason
FROM addon_chat_grants WHERE iid = $1 ORDER BY granted_at DESC, chat_id, thread_id;

-- name: DeleteAddonChatGrant :one
-- The chat, or its topic, as the admin takes it back: was_open tells one that was open until now from
-- one the panel had taken back already.
DELETE FROM addon_chat_grants WHERE iid = $1 AND chat_id = $2 AND thread_id = $3
RETURNING title, (revoked_at IS NULL)::BOOLEAN AS was_open;

-- name: LoseAddonChat :many
-- The panel takes chat back from iid with every topic of it: the bot cannot post there any more.
UPDATE addon_chat_grants SET revoked_at = sqlc.arg(at)::BIGINT, revoke_reason = sqlc.arg(reason)
WHERE iid = sqlc.arg(iid) AND chat_id = sqlc.arg(chat_id) AND revoked_at IS NULL
RETURNING thread_id, title;

-- name: ListInstallsOfAddonChat :many
SELECT DISTINCT iid FROM addon_chat_grants WHERE chat_id = $1 AND revoked_at IS NULL ORDER BY iid;

-- name: ListOpenAddonChats :many
-- The chats open to any installation, once whatever the topics, by what they were called last.
SELECT DISTINCT iid, chat_id, title, username FROM addon_chat_grants WHERE revoked_at IS NULL ORDER BY chat_id, iid;

-- name: RenameAddonChat :many
-- What Telegram calls a chat of iid now, for all its topics: was_private tells one that had no public
-- name until now. The caller holds the lock of the installation.
WITH was AS (
  SELECT g.thread_id, g.username FROM addon_chat_grants g
  WHERE g.iid = sqlc.arg(iid)::TEXT AND g.chat_id = sqlc.arg(chat_id)::BIGINT AND g.revoked_at IS NULL
)
UPDATE addon_chat_grants c SET title = sqlc.arg(title), username = sqlc.arg(username)
FROM was WHERE c.iid = sqlc.arg(iid)::TEXT AND c.chat_id = sqlc.arg(chat_id)::BIGINT AND c.thread_id = was.thread_id
RETURNING (was.username = '')::BOOLEAN AS was_private;

-- name: RaiseAddonGrantRev :exec
-- The grant in force of iid as it was, under a later rev, by which the addon is told that its chats
-- changed. The host is asked for the build under the rev it was before: a chat is nothing to it.
UPDATE addon_grants_v3 SET rev = sqlc.arg(rev), asked_rev = COALESCE(asked_rev, rev) WHERE iid = sqlc.arg(iid) AND slot = 'current';
