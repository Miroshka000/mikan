-- name: EchoSecrets :many
-- What of Telegram's answers and updates the bot's holder may not see (addons/bot/echo), in one
-- round trip for a whole batch: which of their words are tokens of subscriptions, the panel's own
-- and those of imported links, which of their files are pictures the panel sent, when a picture went
-- to one of their chats, or to any (any_chat), and nothing is known of it since (its time), and the
-- settings the links of the panel and of an old one are known by (setting_keys). source names where a
-- row comes from.
SELECT 'settings'::TEXT AS source, s.key AS name, s.value AS value
FROM settings s WHERE s.key = ANY(sqlc.arg(setting_keys)::TEXT[])
UNION ALL
SELECT 'users', '', u.sub_token FROM users u WHERE u.sub_token = ANY(sqlc.arg(words)::TEXT[])
UNION ALL
SELECT 'legacy_sub_tokens', '', l.token FROM legacy_sub_tokens l WHERE l.token = ANY(sqlc.arg(words)::TEXT[])
UNION ALL
SELECT 'addon_panel_media', '', m.unique_id FROM addon_panel_media m WHERE m.unique_id = ANY(sqlc.arg(files)::TEXT[])
UNION ALL
SELECT 'addon_panel_media_sent', s.chat_id::TEXT, s.created_at::TEXT FROM addon_panel_media_sent s
WHERE s.chat_id = ANY(sqlc.arg(chats)::BIGINT[]) OR sqlc.arg(any_chat)::BOOLEAN;

-- name: SendPanelMedia :one
-- A picture with the QR code of a subscription goes to a chat: written before it does.
INSERT INTO addon_panel_media_sent (chat_id, user_id, created_at)
VALUES (sqlc.arg(chat_id), sqlc.arg(user_id), sqlc.arg(created_at)) RETURNING id;

-- name: DropPanelMediaSent :exec
DELETE FROM addon_panel_media_sent WHERE id = sqlc.arg(id);

-- name: RememberPanelMedia :exec
-- The sizes of a picture that was on its way (sent). Of a subscription deleted meanwhile nothing is
-- kept: its address opens nothing any more.
WITH sent AS (DELETE FROM addon_panel_media_sent WHERE id = sqlc.arg(sent)::BIGINT RETURNING user_id)
INSERT INTO addon_panel_media (unique_id, file_sha256, user_id, created_at)
SELECT f.unique_id, f.file_sha256, sent.user_id, sqlc.arg(created_at)::BIGINT
FROM sent
CROSS JOIN (SELECT unnest(sqlc.arg(unique_ids)::TEXT[]) AS unique_id, unnest(sqlc.arg(file_hashes)::TEXT[]) AS file_sha256) AS f
ON CONFLICT (unique_id) DO UPDATE SET file_sha256 = EXCLUDED.file_sha256, user_id = EXCLUDED.user_id, created_at = EXCLUDED.created_at;

-- name: IsPanelMedia :one
-- One of the files is a picture the panel sent.
SELECT EXISTS (SELECT 1 FROM addon_panel_media WHERE file_sha256 = ANY(sqlc.arg(file_sha256s)::TEXT[]));
