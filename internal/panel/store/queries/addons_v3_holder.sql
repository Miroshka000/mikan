-- name: GetAddonBotHolder :one
-- The installation iid as the holder of the bot (§8.2): no row when no slot of its grant has
-- bot:holder. active: it may act with the build of digest now. unheld: updates wait that came
-- while no installation held the bot.
SELECT i.iid, i.tier,
  (i.state NOT IN ('stopped', 'crashloop')
    AND COALESCE(bool_or(g.state = 'active' AND g.digest = sqlc.arg(digest)::TEXT), false))::BOOLEAN AS active,
  EXISTS (SELECT 1 FROM addon_updates u WHERE u.holder_iid IS NULL)::BOOLEAN AS unheld
FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid AND g.permissions ? 'bot:holder'
WHERE i.iid = sqlc.arg(iid) AND i.protocol = 3 AND i.state <> 'removed'
GROUP BY i.iid;

-- name: LockAddonBotHolder :one
-- The same installation while it may act, held until the transaction ends: a suspension, a stop or
-- another holder commits before the updates are handed out, and then there is no row, or after, and
-- then it takes back what they opened. The grant is held too: its change may leave the
-- installation's row as it was.
SELECT i.iid FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid
WHERE i.iid = sqlc.arg(iid) AND i.protocol = 3 AND i.state NOT IN ('stopped', 'crashloop', 'removed')
  AND g.state = 'active' AND g.digest = sqlc.arg(digest)::TEXT AND g.permissions ? 'bot:holder'
LIMIT 1
FOR SHARE OF i, g;

-- name: GetOfficialAddon :one
-- The installation of the addon ref of the catalog, whatever its iid: one that is not removed first. approval
-- and holds_bot are of its grant in force, '' and false without one. An addon of v2 is none, unless it was
-- removed (LockAddonInstallOfPair).
SELECT i.iid, i.state, i.state_reason, i.updated_at, COALESCE(g.approval, '')::TEXT AS approval,
  COALESCE(g.permissions ? 'bot:holder', false)::BOOLEAN AS holds_bot
FROM addon_installs i
LEFT JOIN addon_grants_v3 g ON g.iid = i.iid AND g.slot = 'current'
WHERE i.ref = sqlc.arg(ref) AND i.source_kind = 'catalog' AND (i.protocol = 3 OR i.state = 'removed')
ORDER BY i.state = 'removed', i.iid LIMIT 1;

-- name: CountHeldUpdates :one
SELECT count(*) FROM addon_updates WHERE holder_iid = sqlc.arg(iid)::TEXT;

-- name: AddHeldUpdate :exec
INSERT INTO addon_updates (update_id, body, created_at, holder_iid, tg_id, kind, link)
VALUES (sqlc.arg(update_id), sqlc.arg(body), sqlc.arg(created_at), sqlc.arg(iid)::TEXT, sqlc.arg(tg_id)::BIGINT, sqlc.arg(kind),
  NULLIF(sqlc.arg(link)::TEXT, '')::JSONB)
ON CONFLICT (update_id) DO NOTHING;

-- name: ListUnheldUpdates :many
SELECT update_id, body FROM addon_updates WHERE holder_iid IS NULL ORDER BY update_id LIMIT sqlc.arg(lim)::INT;

-- name: TakeUnheldUpdate :exec
UPDATE addon_updates SET holder_iid = sqlc.arg(iid)::TEXT, tg_id = sqlc.arg(tg_id)::BIGINT, kind = sqlc.arg(kind), body = sqlc.arg(body),
  link = NULLIF(sqlc.arg(link)::TEXT, '')::JSONB
WHERE update_id = sqlc.arg(update_id) AND holder_iid IS NULL;

-- name: DropUnheldUpdate :exec
DELETE FROM addon_updates WHERE update_id = $1 AND holder_iid IS NULL;

-- name: AckHeldUpdates :exec
-- Those iid has got; with another bot, or after a week without updates, the numbers begin anew below
-- its offset, and what it has not got stays. Those of types other than kinds, which it does not ask
-- for, go whatever their number; no kinds are all of them.
DELETE FROM addon_updates WHERE holder_iid = sqlc.arg(iid)::TEXT
  AND (update_id < sqlc.arg(below)::BIGINT AND delivered_at IS NOT NULL
    OR cardinality(sqlc.arg(kinds)::TEXT[]) > 0 AND NOT kind = ANY(sqlc.arg(kinds)::TEXT[]));

-- name: DropHeldUpdates :exec
DELETE FROM addon_updates WHERE holder_iid = sqlc.arg(iid)::TEXT;

-- name: KeepLastHeldUpdates :exec
-- All but the last keep of them go; fewer than keep all stay.
DELETE FROM addon_updates WHERE holder_iid = sqlc.arg(iid)::TEXT AND update_id < (
  SELECT u.update_id FROM addon_updates u WHERE u.holder_iid = sqlc.arg(iid)::TEXT
  ORDER BY u.update_id DESC LIMIT 1 OFFSET sqlc.arg(keep)::INT - 1);

-- name: ListHeldUpdates :many
-- Those from from_id on, and those below it that iid has not got yet. No kinds are all of them.
SELECT update_id, body, tg_id::BIGINT AS tg_id, COALESCE(kind, '')::TEXT AS kind, COALESCE(link::TEXT, '')::TEXT AS link, COALESCE(delivered_at, 0)::BIGINT AS delivered_at
FROM addon_updates
WHERE holder_iid = sqlc.arg(iid)::TEXT AND (update_id >= sqlc.arg(from_id)::BIGINT OR delivered_at IS NULL)
  AND (cardinality(sqlc.arg(kinds)::TEXT[]) = 0 OR kind = ANY(sqlc.arg(kinds)::TEXT[]))
ORDER BY update_id LIMIT sqlc.arg(lim)::INT;

-- name: HandOutUpdates :exec
-- The updates the holder gets now; the accounts of those it gets for the first time become its
-- contacts, as of when they wrote.
WITH handed AS (
  UPDATE addon_updates SET delivered_at = sqlc.arg(now)::BIGINT
  WHERE holder_iid = sqlc.arg(iid)::TEXT AND update_id = ANY(sqlc.arg(ids)::BIGINT[]) AND delivered_at IS NULL
  RETURNING tg_id, created_at)
INSERT INTO addon_contacts (iid, tg_id, first_at, last_at)
SELECT sqlc.arg(iid)::TEXT, h.tg_id, min(h.created_at), max(h.created_at) FROM handed h GROUP BY h.tg_id
ON CONFLICT (iid, tg_id) DO UPDATE SET last_at = GREATEST(addon_contacts.last_at, EXCLUDED.last_at);

-- name: OpenAddonInteractions :exec
-- Interactions of iid, new or given again, and the access to their accounts (§4.7). None ends
-- sooner than it did. The other live ones of the accounts in writing last until until as well. The
-- hashes are each once.
WITH given AS (
  SELECT unnest(sqlc.arg(hashes)::TEXT[]) AS hash, unnest(sqlc.arg(accounts)::TEXT[]) AS account,
    unnest(sqlc.arg(tg_ids)::BIGINT[]) AS tg_id, unnest(sqlc.arg(ends)::BIGINT[]) AS expires_at),
  prolonged AS (
    UPDATE addon_interactions i SET expires_at = sqlc.arg(until)::BIGINT
    WHERE i.iid = sqlc.arg(iid)::TEXT AND i.expires_at > sqlc.arg(now)::BIGINT AND i.expires_at < sqlc.arg(until)::BIGINT
      AND i.tg_id = ANY(sqlc.arg(writing)::BIGINT[]) AND NOT i.hash = ANY(sqlc.arg(hashes)::TEXT[])),
  opened AS (
    INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at)
    SELECT sqlc.arg(iid)::TEXT, 'account', g.tg_id::TEXT, 'interaction', max(g.expires_at) FROM given g
    WHERE g.expires_at > sqlc.arg(now)::BIGINT GROUP BY g.tg_id
    ON CONFLICT (iid, kind, object_id, source) DO UPDATE SET expires_at = GREATEST(addon_object_access.expires_at, EXCLUDED.expires_at))
INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at)
SELECT g.hash, sqlc.arg(iid)::TEXT, g.account, g.tg_id, sqlc.arg(source)::TEXT, sqlc.arg(now)::BIGINT, g.expires_at FROM given g
ON CONFLICT (hash) DO UPDATE SET expires_at = GREATEST(addon_interactions.expires_at, EXCLUDED.expires_at)
WHERE addon_interactions.iid = EXCLUDED.iid;

-- name: AddAddonOwnMessages :exec
-- One that is known already counts from now again, in the topic it is in.
INSERT INTO addon_bot_messages (iid, chat_id, message_id, thread_id, kind, at)
SELECT DISTINCT sqlc.arg(iid)::TEXT, sqlc.arg(chat_id)::BIGINT, m.id, sqlc.arg(thread_id)::BIGINT, 'own', sqlc.arg(at)::BIGINT
FROM unnest(sqlc.arg(message_ids)::BIGINT[]) AS m(id)
ON CONFLICT (iid, chat_id, message_id) DO UPDATE SET at = GREATEST(addon_bot_messages.at, EXCLUDED.at)
WHERE addon_bot_messages.kind = 'own';

-- name: AddAddonIncomingMessages :exec
-- One that is known already keeps its time: its 48 hours do not start anew.
INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, at)
SELECT DISTINCT sqlc.arg(iid)::TEXT, sqlc.arg(chat_id)::BIGINT, m.id, 'incoming', sqlc.arg(at)::BIGINT
FROM unnest(sqlc.arg(message_ids)::BIGINT[]) AS m(id)
ON CONFLICT DO NOTHING;

-- name: AddAddonIncomingPicture :exec
INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, file_id, file_unique_id, at)
VALUES (sqlc.arg(iid), sqlc.arg(chat_id), sqlc.arg(message_id), 'incoming', sqlc.arg(file_id)::TEXT, sqlc.arg(file_unique_id)::TEXT, sqlc.arg(at))
ON CONFLICT DO NOTHING;

-- name: GetAddonIncomingPicture :one
-- The picture of a message that came to iid after since.
SELECT CAST(file_id AS TEXT) AS file_id, CAST(file_unique_id AS TEXT) AS file_unique_id FROM addon_bot_messages
WHERE iid = sqlc.arg(iid) AND chat_id = sqlc.arg(chat_id) AND message_id = sqlc.arg(message_id)
  AND kind = 'incoming' AND file_id IS NOT NULL AND at > sqlc.arg(since)::BIGINT;

-- name: ListAddonBotMessages :many
-- Which of the messages, a chat and a number each, iid may name and whose they are. The message of
-- a chat's menu is the holder's own whoever sent it. An incoming one counts after since.
WITH asked AS (SELECT unnest(sqlc.arg(chat_ids)::BIGINT[]) AS chat_id, unnest(sqlc.arg(message_ids)::BIGINT[]) AS message_id)
SELECT m.chat_id, m.message_id, m.thread_id, m.kind FROM asked a
JOIN addon_bot_messages m ON m.iid = sqlc.arg(iid)::TEXT AND m.chat_id = a.chat_id AND m.message_id = a.message_id
WHERE m.kind = 'own' OR m.at > sqlc.arg(since)::BIGINT
UNION
SELECT c.tg_id, c.menu_msg_id, 0, 'own' FROM asked a
JOIN tg_chats c ON c.tg_id = a.chat_id AND c.menu_msg_id = a.message_id
WHERE a.message_id > 0;

-- name: PruneAddonIncomingMessages :execrows
DELETE FROM addon_bot_messages
WHERE kind = 'incoming' AND at <= sqlc.arg(before)::BIGINT AND (iid, chat_id, message_id) IN (
  SELECT m.iid, m.chat_id, m.message_id FROM addon_bot_messages m
  WHERE m.kind = 'incoming' AND m.at <= sqlc.arg(before)::BIGINT
  LIMIT sqlc.arg(batch)::INT);

-- name: PruneAddonOwnMessages :execrows
-- The messages an installation sent before that time, but for the last keep of each chat: of the
-- private chats (their ids are positive) or of the others.
DELETE FROM addon_bot_messages
WHERE kind = 'own' AND at <= sqlc.arg(before)::BIGINT AND (iid, chat_id, message_id) IN (
  SELECT m.iid, m.chat_id, m.message_id FROM addon_bot_messages m
  WHERE m.kind = 'own' AND m.at <= sqlc.arg(before)::BIGINT AND (m.chat_id > 0) = sqlc.arg(private)::BOOLEAN
    AND EXISTS (SELECT 1 FROM addon_bot_messages n
      WHERE n.iid = m.iid AND n.chat_id = m.chat_id AND n.message_id > m.message_id AND n.kind = 'own'
      ORDER BY n.message_id OFFSET sqlc.arg(keep)::INT - 1)
  LIMIT sqlc.arg(batch)::INT);
