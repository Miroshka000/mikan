-- name: ListAccountSubscriptions :many
-- The subscriptions ids with what the texts of a bot tell beside their own rows: the name of the
-- tariff, '' without one, and how many devices are bound.
SELECT sqlc.embed(u), COALESCE(t.name, '')::TEXT AS tariff,
  (SELECT count(*) FROM bound_devices d WHERE d.user_id = u.id) AS devices
FROM users u LEFT JOIN tariffs t ON t.id = u.tariff_id
WHERE u.id = ANY(sqlc.arg(ids)::BIGINT[]);
