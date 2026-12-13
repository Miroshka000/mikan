-- name: AddUserSites :exec
-- Adds a batch's bytes by site, a row per subscription and site: the caller sums the sites
-- two slots of a subscription share, as one INSERT cannot update a row twice. In user and
-- site order, so two nodes' batches take the rows' locks in turn.
INSERT INTO user_sites (day, user_id, site, up, down)
SELECT sqlc.arg(day)::bigint, v.user_id, v.site, v.up, v.down
FROM (SELECT unnest(sqlc.arg(user_ids)::bigint[]) AS user_id, unnest(sqlc.arg(sites)::text[]) AS site,
             unnest(sqlc.arg(up)::bigint[]) AS up, unnest(sqlc.arg(down)::bigint[]) AS down) AS v
ORDER BY v.user_id, v.site
ON CONFLICT (user_id, day, site) DO UPDATE SET up = user_sites.up + EXCLUDED.up, down = user_sites.down + EXCLUDED.down;

-- name: UserSites :many
SELECT site, sum(up)::bigint AS up, sum(down)::bigint AS down FROM user_sites
WHERE user_id = sqlc.arg(user_id) AND day >= sqlc.arg(since)
GROUP BY site ORDER BY sum(up) + sum(down) DESC LIMIT sqlc.arg(lim);

-- name: PruneUserSites :execrows
DELETE FROM user_sites WHERE day < $1;

-- name: ClearUserSites :execrows
-- Everything the nodes counted by site, of every subscription: the admin's clean slate.
DELETE FROM user_sites;

-- name: UserSitesSince :one
-- The first day kept, 0 when nothing is: by the day's index, without reading the rows.
SELECT coalesce(min(day), 0)::bigint AS since FROM user_sites;
