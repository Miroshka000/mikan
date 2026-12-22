-- name: ListPlaceholderSubscriptions :many
-- What the placeholders of a message to Telegram account tg_id may stand for: its subscriptions
-- alone, the current one first (the one the bot shows: tg_chats.current while it is still the
-- account's, the oldest link otherwise). The token and its owner are read in one statement, so
-- a subscription moved to another account a moment ago gives nothing.
SELECT u.id, u.sub_token, COALESCE(m.group_id, t.group_id, 0)::BIGINT AS group_id
FROM tg_links l
JOIN users u ON u.id = l.user_id
LEFT JOIN tg_chats c ON c.tg_id = l.tg_id
LEFT JOIN user_group_members m ON m.user_id = u.id
LEFT JOIN user_group_tariffs t ON t.tariff_id = u.tariff_id
WHERE l.tg_id = $1
ORDER BY COALESCE(c.current = u.id, false) DESC, l.created_at, u.id;
