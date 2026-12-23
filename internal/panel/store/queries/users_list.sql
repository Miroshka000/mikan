-- name: ListUserIDsMatching :many
-- A page of the users list (GET /api/v1/users), or the users a bulk action by filter takes:
-- the ids the filter matches, newest first; with attention, out of traffic, then expiring,
-- then expired. The filter is written alike here and in CountUsersMatching, the state and the
-- group in CountUserFacets too (keep them alike; the list's test holds them to the filter as
-- it was worked out in Go):
--   state is domain.State: disabled, expired, limited (past the base quota with no main
--     grant left: g), expiring (the term ends within expiring_within seconds), else active;
--   folder: any_folder, or folder_id (NULL: outside the folders);
--   group: any_group, or group_id (NULL: none), a user's group being its own, else its
--     tariff's (domain.GroupOf);
--   source and hidden: NULL takes any; states: empty (or NULL) takes any;
--   q: empty is no search, else it is in the text the caller may search (api: userSearch):
--     with search_admin_fields (the admin, a key, an operator) the name, contact, note and
--     tags joined by spaces, or a value of the user's own fields (fv); without it (an addon:
--     no field of class admin is an addon's, and the total and the ids would tell it) the
--     name and the tags with search_name, else the tags alone. Both sides are lowercased as
--     Go lowercases (pg_c_utf8: Unicode's simple case mapping, whatever the database's
--     locale), and q is compared as bytes, as strings.Contains does: a search may hold a NUL,
--     which no text in PostgreSQL does (nor may a text parameter), and is then found nowhere.
-- The grants and the fields are joined, not looked up per user: a subquery in the CASE or
-- the OR is costed as if it ran for every user, and a cost that high has PostgreSQL compile
-- the query (JIT) for longer than it runs. Unused, both joins go away with their parameters.
SELECT users.id
FROM users
LEFT JOIN user_group_members m ON m.user_id = users.id
LEFT JOIN user_group_tariffs gt ON gt.tariff_id = users.tariff_id
LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
           WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::bigint)) g
  ON g.user_id = users.id
LEFT JOIN (SELECT DISTINCT user_id FROM user_field_values
           WHERE sqlc.arg(search_admin_fields)::boolean AND sqlc.arg(q)::bytea <> ''
             AND position(sqlc.arg(q)::bytea IN convert_to(lower(value COLLATE pg_c_utf8), 'UTF8')) > 0) fv
  ON fv.user_id = users.id
CROSS JOIN LATERAL (SELECT CASE
    WHEN users.status = 'disabled' THEN 'disabled'
    WHEN users.expires_at <= sqlc.arg(now)::bigint THEN 'expired'
    WHEN users.traffic_limit <= users.used_up + users.used_down AND g.user_id IS NULL THEN 'limited'
    WHEN users.expires_at <= sqlc.arg(now)::bigint + sqlc.arg(expiring_within)::bigint THEN 'expiring'
    ELSE 'active' END AS state) s
WHERE (sqlc.arg(any_folder)::boolean OR users.folder_id = sqlc.narg(folder_id)::bigint
       OR (sqlc.narg(folder_id)::bigint IS NULL AND users.folder_id IS NULL))
  AND (sqlc.arg(any_group)::boolean OR COALESCE(m.group_id, gt.group_id) = sqlc.narg(group_id)::bigint
       OR (sqlc.narg(group_id)::bigint IS NULL AND COALESCE(m.group_id, gt.group_id) IS NULL))
  AND (sqlc.narg(source)::text IS NULL OR users.source = sqlc.narg(source)::text)
  AND (sqlc.narg(hidden)::boolean IS NULL OR (users.hidden <> 0) = sqlc.narg(hidden)::boolean)
  AND (COALESCE(cardinality(sqlc.arg(states)::text[]), 0) = 0 OR s.state = ANY(sqlc.arg(states)::text[]))
  AND (sqlc.arg(q)::bytea = '' OR fv.user_id IS NOT NULL
       OR position(sqlc.arg(q)::bytea IN convert_to(lower((CASE
            WHEN sqlc.arg(search_admin_fields)::boolean THEN users.name || ' ' || users.contact || ' ' || users.note || ' ' || users.tags
            WHEN sqlc.arg(search_name)::boolean THEN users.name || ' ' || users.tags
            ELSE users.tags END) COLLATE pg_c_utf8), 'UTF8')) > 0)
ORDER BY CASE WHEN sqlc.arg(attention)::boolean THEN CASE s.state WHEN 'limited' THEN 0 WHEN 'expiring' THEN 1 ELSE 2 END END,
  users.id DESC
LIMIT sqlc.arg(lim)::bigint OFFSET sqlc.arg(off)::bigint;

-- name: ListUserIDsMatchingSorted :many
-- Same filter as ListUserIDsMatching, with a caller-chosen sort column (created, traffic,
-- expiry, name) and direction (asc, desc). Kept separate so the default list page still reads
-- straight off users_pkey backwards without a Sort node.
SELECT users.id
FROM users
LEFT JOIN user_group_members m ON m.user_id = users.id
LEFT JOIN user_group_tariffs gt ON gt.tariff_id = users.tariff_id
LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
           WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::bigint)) g
  ON g.user_id = users.id
LEFT JOIN (SELECT DISTINCT user_id FROM user_field_values
           WHERE sqlc.arg(search_admin_fields)::boolean AND sqlc.arg(q)::bytea <> ''
             AND position(sqlc.arg(q)::bytea IN convert_to(lower(value COLLATE pg_c_utf8), 'UTF8')) > 0) fv
  ON fv.user_id = users.id
CROSS JOIN LATERAL (SELECT CASE
    WHEN users.status = 'disabled' THEN 'disabled'
    WHEN users.expires_at <= sqlc.arg(now)::bigint THEN 'expired'
    WHEN users.traffic_limit <= users.used_up + users.used_down AND g.user_id IS NULL THEN 'limited'
    WHEN users.expires_at <= sqlc.arg(now)::bigint + sqlc.arg(expiring_within)::bigint THEN 'expiring'
    ELSE 'active' END AS state) s
WHERE (sqlc.arg(any_folder)::boolean OR users.folder_id = sqlc.narg(folder_id)::bigint
       OR (sqlc.narg(folder_id)::bigint IS NULL AND users.folder_id IS NULL))
  AND (sqlc.arg(any_group)::boolean OR COALESCE(m.group_id, gt.group_id) = sqlc.narg(group_id)::bigint
       OR (sqlc.narg(group_id)::bigint IS NULL AND COALESCE(m.group_id, gt.group_id) IS NULL))
  AND (sqlc.narg(source)::text IS NULL OR users.source = sqlc.narg(source)::text)
  AND (sqlc.narg(hidden)::boolean IS NULL OR (users.hidden <> 0) = sqlc.narg(hidden)::boolean)
  AND (COALESCE(cardinality(sqlc.arg(states)::text[]), 0) = 0 OR s.state = ANY(sqlc.arg(states)::text[]))
  AND (sqlc.arg(q)::bytea = '' OR fv.user_id IS NOT NULL
       OR position(sqlc.arg(q)::bytea IN convert_to(lower((CASE
            WHEN sqlc.arg(search_admin_fields)::boolean THEN users.name || ' ' || users.contact || ' ' || users.note || ' ' || users.tags
            WHEN sqlc.arg(search_name)::boolean THEN users.name || ' ' || users.tags
            ELSE users.tags END) COLLATE pg_c_utf8), 'UTF8')) > 0)
ORDER BY CASE WHEN sqlc.arg(attention)::boolean THEN CASE s.state WHEN 'limited' THEN 0 WHEN 'expiring' THEN 1 ELSE 2 END END,
  CASE WHEN sqlc.arg(sort_by)::text = 'created' AND sqlc.arg(sort_dir)::text = 'asc' THEN users.id END ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'created' AND sqlc.arg(sort_dir)::text = 'desc' THEN users.id END DESC,
  CASE WHEN sqlc.arg(sort_by)::text = 'traffic' AND sqlc.arg(sort_dir)::text = 'asc' THEN users.used_up + users.used_down END ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'traffic' AND sqlc.arg(sort_dir)::text = 'desc' THEN users.used_up + users.used_down END DESC,
  CASE WHEN sqlc.arg(sort_by)::text = 'expiry' AND sqlc.arg(sort_dir)::text = 'asc' THEN users.expires_at END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_by)::text = 'expiry' AND sqlc.arg(sort_dir)::text = 'desc' THEN users.expires_at END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN lower(users.name COLLATE pg_c_utf8) END ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN lower(users.name COLLATE pg_c_utf8) END DESC,
  CASE WHEN sqlc.arg(sort_dir)::text = 'asc' AND sqlc.arg(sort_by)::text <> 'expiry' THEN users.id END ASC,
  users.id DESC
LIMIT sqlc.arg(lim)::bigint OFFSET sqlc.arg(off)::bigint;

-- name: CountUsersMatching :one
-- How many users the filter of ListUserIDsMatching matches.
SELECT count(*)
FROM users
LEFT JOIN user_group_members m ON m.user_id = users.id
LEFT JOIN user_group_tariffs gt ON gt.tariff_id = users.tariff_id
LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
           WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::bigint)) g
  ON g.user_id = users.id
LEFT JOIN (SELECT DISTINCT user_id FROM user_field_values
           WHERE sqlc.arg(search_admin_fields)::boolean AND sqlc.arg(q)::bytea <> ''
             AND position(sqlc.arg(q)::bytea IN convert_to(lower(value COLLATE pg_c_utf8), 'UTF8')) > 0) fv
  ON fv.user_id = users.id
CROSS JOIN LATERAL (SELECT CASE
    WHEN users.status = 'disabled' THEN 'disabled'
    WHEN users.expires_at <= sqlc.arg(now)::bigint THEN 'expired'
    WHEN users.traffic_limit <= users.used_up + users.used_down AND g.user_id IS NULL THEN 'limited'
    WHEN users.expires_at <= sqlc.arg(now)::bigint + sqlc.arg(expiring_within)::bigint THEN 'expiring'
    ELSE 'active' END AS state) s
WHERE (sqlc.arg(any_folder)::boolean OR users.folder_id = sqlc.narg(folder_id)::bigint
       OR (sqlc.narg(folder_id)::bigint IS NULL AND users.folder_id IS NULL))
  AND (sqlc.arg(any_group)::boolean OR COALESCE(m.group_id, gt.group_id) = sqlc.narg(group_id)::bigint
       OR (sqlc.narg(group_id)::bigint IS NULL AND COALESCE(m.group_id, gt.group_id) IS NULL))
  AND (sqlc.narg(source)::text IS NULL OR users.source = sqlc.narg(source)::text)
  AND (sqlc.narg(hidden)::boolean IS NULL OR (users.hidden <> 0) = sqlc.narg(hidden)::boolean)
  AND (COALESCE(cardinality(sqlc.arg(states)::text[]), 0) = 0 OR s.state = ANY(sqlc.arg(states)::text[]))
  AND (sqlc.arg(q)::bytea = '' OR fv.user_id IS NOT NULL
       OR position(sqlc.arg(q)::bytea IN convert_to(lower((CASE
            WHEN sqlc.arg(search_admin_fields)::boolean THEN users.name || ' ' || users.contact || ' ' || users.note || ' ' || users.tags
            WHEN sqlc.arg(search_name)::boolean THEN users.name || ' ' || users.tags
            ELSE users.tags END) COLLATE pg_c_utf8), 'UTF8')) > 0);

-- name: CountUserFacets :many
-- How many users there are of each kind the list counts by on its first page: by folder (0:
-- none), group (0: none; ListUserIDsMatching's group), source, hidden and state (its CASE).
-- The list adds the kinds up by its filter (api: userFacets.add): one pass over the users for
-- every count. The search leaves the counts as they are, so it is not here.
SELECT CAST(COALESCE(users.folder_id, 0) AS bigint) AS folder_id,
  CAST(COALESCE(m.group_id, gt.group_id, 0) AS bigint) AS group_id,
  users.source, users.hidden <> 0 AS hidden, CAST(s.state AS text) AS state, count(*) AS n
FROM users
LEFT JOIN user_group_members m ON m.user_id = users.id
LEFT JOIN user_group_tariffs gt ON gt.tariff_id = users.tariff_id
LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
           WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::bigint)) g
  ON g.user_id = users.id
CROSS JOIN LATERAL (SELECT CASE
    WHEN users.status = 'disabled' THEN 'disabled'
    WHEN users.expires_at <= sqlc.arg(now)::bigint THEN 'expired'
    WHEN users.traffic_limit <= users.used_up + users.used_down AND g.user_id IS NULL THEN 'limited'
    WHEN users.expires_at <= sqlc.arg(now)::bigint + sqlc.arg(expiring_within)::bigint THEN 'expiring'
    ELSE 'active' END AS state) s
GROUP BY 1, 2, 3, 4, 5;
