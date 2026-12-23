-- name: ListAccountSubscriptions :many
-- The subscriptions ids with what the texts of a bot tell beside their own rows: the name of the
-- tariff, '' without one, and how many devices are bound.
SELECT sqlc.embed(u), COALESCE(t.name, '')::TEXT AS tariff,
  (SELECT count(*) FROM bound_devices d WHERE d.user_id = u.id) AS devices
FROM users u LEFT JOIN tariffs t ON t.id = u.tariff_id
WHERE u.id = ANY(sqlc.arg(ids)::BIGINT[]);

-- name: GetAccountSubscription :one
-- The subscription user_id of the account tg_id; no row for another's and for one that is not there.
SELECT u.* FROM tg_links l JOIN users u ON u.id = l.user_id
WHERE l.tg_id = sqlc.arg(tg_id) AND l.user_id = sqlc.arg(user_id);

-- name: ListAccountDevices :many
-- The devices bound to the subscriptions ids with what each used since. Neither the id the app sent
-- nor an address: shared is the place of the apps that send none.
SELECT d.id, d.user_id, d.name, d.model, d.os, d.os_version, d.app, (d.hwid = '')::BOOLEAN AS shared, d.last_seen,
  (COALESCE(t.up, 0) + COALESCE(t.down, 0))::BIGINT AS traffic
FROM bound_devices d LEFT JOIN slot_traffic t ON t.slot_id = d.slot_id
WHERE d.user_id = ANY(sqlc.arg(ids)::BIGINT[]) ORDER BY d.user_id, d.created_at, d.id;

-- name: ListAccountPools :many
-- The server groups the subscriptions ids have with a limit of their own.
SELECT * FROM user_pools WHERE user_id = ANY(sqlc.arg(ids)::BIGINT[]) AND mode = 'own' ORDER BY user_id, pool_id;

-- name: ListAccountBalanceOps :many
-- before: the page after the one that ended with that id; 0: the first.
SELECT * FROM balance_ops WHERE tg_id = sqlc.arg(tg_id) AND (sqlc.arg(before)::BIGINT = 0 OR id < sqlc.arg(before)::BIGINT)
ORDER BY id DESC LIMIT sqlc.arg(lim);
