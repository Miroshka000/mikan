-- name: LockAddonNoticeHolder :one
-- The installation iid while its build of digest may act and its grant holds the bot and gives the
-- notices (§7.5), held until the transaction ends as LockAddonBotHolder holds it: a suspension takes
-- back what the notices opened, or commits first, and then there is no row.
SELECT i.iid FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid
WHERE i.iid = sqlc.arg(iid) AND i.protocol = 3 AND i.state NOT IN ('stopped', 'crashloop', 'removed')
  AND g.state = 'active' AND g.digest = sqlc.arg(digest)::TEXT AND g.permissions ?& ARRAY['bot:holder', 'bot:notices']
LIMIT 1
FOR SHARE OF i, g;

-- name: ListNoticeSubscriptions :many
-- The subscriptions ids, each with the account it is linked to now (0: none).
SELECT sqlc.embed(u), COALESCE(l.tg_id, 0)::BIGINT AS tg_id
FROM users u LEFT JOIN tg_links l ON l.user_id = u.id
WHERE u.id = ANY(sqlc.arg(ids)::BIGINT[]);

-- name: ListTariffNames :many
SELECT id, name FROM tariffs WHERE id = ANY(sqlc.arg(ids)::BIGINT[]);
