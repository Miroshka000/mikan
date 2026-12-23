-- name: GetTgChat :one
SELECT * FROM tg_chats WHERE tg_id = $1;

-- name: UpsertTgChat :exec
INSERT INTO tg_chats (tg_id, username, first_name, created_at, updated_at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (tg_id) DO UPDATE SET username = excluded.username, first_name = excluded.first_name, blocked = 0, updated_at = excluded.updated_at;

-- name: SetTgMenu :exec
UPDATE tg_chats SET menu_msg_id = $1 WHERE tg_id = $2;

-- name: SetTgCurrent :exec
UPDATE tg_chats SET current = $1 WHERE tg_id = $2;

-- name: SetAccountMenu :exec
-- SetTgMenu and SetTgCurrent for an account in an interaction: a press alone brings no chat of its own.
INSERT INTO tg_chats (tg_id, menu_msg_id, created_at, updated_at) VALUES (sqlc.arg(tg_id), sqlc.arg(menu_msg_id), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (tg_id) DO UPDATE SET menu_msg_id = excluded.menu_msg_id;

-- name: SetAccountCurrent :exec
INSERT INTO tg_chats (tg_id, current, created_at, updated_at) VALUES (sqlc.arg(tg_id), sqlc.arg(current), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (tg_id) DO UPDATE SET current = excluded.current;

-- name: SetTgBlocked :exec
UPDATE tg_chats SET blocked = $1 WHERE tg_id = $2;

-- name: LinkTg :exec
-- The account is a client from now on, whatever happens to the link (tg_clients).
WITH linked AS (
  INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, $3)
  ON CONFLICT (user_id) DO UPDATE SET tg_id = excluded.tg_id, created_at = excluded.created_at
  RETURNING tg_id, created_at
)
INSERT INTO tg_clients (tg_id, since) SELECT tg_id, created_at FROM linked
ON CONFLICT (tg_id) DO NOTHING;

-- name: WasClient :one
-- Whether the account ever had a subscription linked, now or before.
SELECT EXISTS (SELECT 1 FROM tg_clients WHERE tg_id = $1);

-- name: UnlinkTg :execrows
DELETE FROM tg_links WHERE user_id = $1;

-- name: UnlinkTgFrom :execrows
DELETE FROM tg_links WHERE user_id = sqlc.arg(user_id) AND tg_id = sqlc.arg(tg_id);

-- name: UseTgLinkCode :one
-- The account that came with the code first: tg_id, unless another did.
INSERT INTO tg_link_uses (code_sha256, tg_id, until) VALUES (sqlc.arg(code_sha256), sqlc.arg(tg_id), sqlc.arg(until))
ON CONFLICT (code_sha256) DO UPDATE SET until = tg_link_uses.until
RETURNING tg_id;

-- name: PruneTgLinkUses :exec
DELETE FROM tg_link_uses WHERE until < sqlc.arg(now)::BIGINT;

-- name: GetTgLink :one
SELECT * FROM tg_links WHERE user_id = $1;

-- name: ListTgLinksOf :many
-- The subscriptions a Telegram account owns, oldest link first.
SELECT u.* FROM tg_links l JOIN users u ON u.id = l.user_id WHERE l.tg_id = $1 ORDER BY l.created_at, u.id;

-- name: CountTgLinksOf :one
SELECT COUNT(*) FROM tg_links WHERE tg_id = $1;

-- name: TgLinkOfUser :one
SELECT l.tg_id, COALESCE(c.username, '') AS username, COALESCE(c.first_name, '') AS first_name
FROM tg_links l LEFT JOIN tg_chats c ON c.tg_id = l.tg_id WHERE l.user_id = $1;

-- name: CountTgChats :one
SELECT COUNT(DISTINCT tg_id) FROM tg_links;

-- name: BroadcastTargets :many
-- Accounts with a linked subscription that did not block the bot.
SELECT DISTINCT l.tg_id FROM tg_links l LEFT JOIN tg_chats c ON c.tg_id = l.tg_id WHERE COALESCE(c.blocked, 0) = 0;

-- name: CountTgLinks :one
SELECT COUNT(*) FROM tg_links;

-- name: LockTgLinks :exec
-- The subscriptions of one Telegram account are linked one transaction at a time.
SELECT pg_advisory_xact_lock(hashtextextended('mikan-tg-links:' || CAST(sqlc.arg(tg_id) AS BIGINT), 0));

-- name: ForgetBotMessages :exec
-- What is kept by the numbers of one bot, as another takes its place: its updates nobody has taken, the
-- messages an installation may name and the menus.
WITH updates AS (DELETE FROM addon_updates), messages AS (DELETE FROM addon_bot_messages)
UPDATE tg_chats SET menu_msg_id = 0 WHERE menu_msg_id <> 0;
