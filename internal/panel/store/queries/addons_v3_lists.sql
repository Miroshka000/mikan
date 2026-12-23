-- name: ListOpenUsers :one
-- A page of the users list as an addon's grant opens it (§4.7): by the id, the newest first, before the
-- id before, and how many the filter matches in all. The filter is ListUserIDsMatching's without the
-- fields of class admin in its search.
-- open_users is the subscriptions a v3auth.ListFilter opens, the union of its selectors, written alike
-- in every query of the addons' lists (sqlc shares no text between queries; TestOpenUsersIsOneText holds
-- them to it), its arguments made by v3store.OpenUsersOf. What it opens is what ObjectResolver.Match
-- opens one by one: the segment is AddonObjectInSegment's, the state domain.State's (keep them alike).
-- Own and contacts go by their keys; all and a segment read the users whole, as the admin's list does.
WITH open_users AS (
  SELECT u.id FROM users u WHERE sqlc.arg(all_users)::BOOLEAN
  UNION
  SELECT u.id FROM addon_object_access o JOIN users u ON u.id = o.object_id::BIGINT
  WHERE o.iid = sqlc.arg(own_iid)::TEXT AND o.kind = 'user' AND o.source = 'own'
  UNION
  SELECT l.user_id FROM addon_contacts c JOIN tg_links l ON l.tg_id = c.tg_id
  WHERE c.iid = sqlc.arg(contacts_iid)::TEXT AND c.last_at >= sqlc.arg(contacts_since)::BIGINT
  UNION
  SELECT u.id FROM users u
  LEFT JOIN user_group_members m ON m.user_id = u.id
  LEFT JOIN user_group_tariffs gt ON gt.tariff_id = u.tariff_id
  LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
             WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)) g
    ON g.user_id = u.id
  WHERE sqlc.arg(by_segment)::BOOLEAN
    AND (cardinality(sqlc.arg(tariffs)::BIGINT[]) = 0 OR u.tariff_id = ANY(sqlc.arg(tariffs)::BIGINT[]))
    AND (cardinality(sqlc.arg(groups)::BIGINT[]) = 0 OR COALESCE(m.group_id, gt.group_id) = ANY(sqlc.arg(groups)::BIGINT[]))
    AND (cardinality(sqlc.arg(folders)::BIGINT[]) = 0 OR u.folder_id = ANY(sqlc.arg(folders)::BIGINT[]))
    AND (cardinality(sqlc.arg(tags)::TEXT[]) = 0 OR u.tags::JSONB ?| sqlc.arg(tags)::TEXT[])
    AND (cardinality(sqlc.arg(segment_states)::TEXT[]) = 0 OR CASE
      WHEN u.status = 'disabled' THEN 'disabled'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
      WHEN u.traffic_limit <= u.used_up + u.used_down AND g.user_id IS NULL THEN 'limited'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT + sqlc.arg(expiring_within)::BIGINT THEN 'expiring'
      ELSE 'active' END = ANY(sqlc.arg(segment_states)::TEXT[]))
    AND (cardinality(sqlc.arg(annotations)::TEXT[]) = 0 OR sqlc.arg(annotations)::TEXT[] <@ ARRAY(
      SELECT a.iid || ':x.' || split_part(i.ref, '/', 1) || '.' || a.key || '=' || a.value
      FROM addon_annotations a JOIN addon_installs i ON i.iid = a.iid
      WHERE a.user_id = u.id AND i.state <> 'removed'))
),
matched AS MATERIALIZED (
  SELECT users.id
  FROM open_users
  JOIN users ON users.id = open_users.id
  LEFT JOIN user_group_members m ON m.user_id = users.id
  LEFT JOIN user_group_tariffs gt ON gt.tariff_id = users.tariff_id
  LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
             WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)) g
    ON g.user_id = users.id
  CROSS JOIN LATERAL (SELECT CASE
      WHEN users.status = 'disabled' THEN 'disabled'
      WHEN users.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
      WHEN users.traffic_limit <= users.used_up + users.used_down AND g.user_id IS NULL THEN 'limited'
      WHEN users.expires_at <= sqlc.arg(now)::BIGINT + sqlc.arg(expiring_within)::BIGINT THEN 'expiring'
      ELSE 'active' END AS state) s
  WHERE (sqlc.arg(any_folder)::BOOLEAN OR users.folder_id = sqlc.narg(folder_id)::BIGINT
         OR (sqlc.narg(folder_id)::BIGINT IS NULL AND users.folder_id IS NULL))
    AND (sqlc.arg(any_group)::BOOLEAN OR COALESCE(m.group_id, gt.group_id) = sqlc.narg(group_id)::BIGINT
         OR (sqlc.narg(group_id)::BIGINT IS NULL AND COALESCE(m.group_id, gt.group_id) IS NULL))
    AND (sqlc.narg(source)::TEXT IS NULL OR users.source = sqlc.narg(source)::TEXT)
    AND (sqlc.narg(hidden)::BOOLEAN IS NULL OR (users.hidden <> 0) = sqlc.narg(hidden)::BOOLEAN)
    AND (COALESCE(cardinality(sqlc.arg(states)::TEXT[]), 0) = 0 OR s.state = ANY(sqlc.arg(states)::TEXT[]))
    AND (sqlc.arg(q)::BYTEA = ''
         OR position(sqlc.arg(q)::BYTEA IN convert_to(lower((CASE
              WHEN sqlc.arg(search_name)::BOOLEAN THEN users.name || ' ' || users.tags
              ELSE users.tags END) COLLATE pg_c_utf8), 'UTF8')) > 0)
)
SELECT (SELECT count(*) FROM matched)::BIGINT AS total,
  ARRAY(SELECT p.id FROM matched p WHERE p.id < sqlc.arg(before)::BIGINT ORDER BY p.id DESC LIMIT sqlc.arg(lim)::BIGINT)::BIGINT[] AS ids;

-- name: ListOpenUsersOf :many
-- Those of ids that exist and are open, by the id.
WITH open_users AS (
  SELECT u.id FROM users u WHERE sqlc.arg(all_users)::BOOLEAN
  UNION
  SELECT u.id FROM addon_object_access o JOIN users u ON u.id = o.object_id::BIGINT
  WHERE o.iid = sqlc.arg(own_iid)::TEXT AND o.kind = 'user' AND o.source = 'own'
  UNION
  SELECT l.user_id FROM addon_contacts c JOIN tg_links l ON l.tg_id = c.tg_id
  WHERE c.iid = sqlc.arg(contacts_iid)::TEXT AND c.last_at >= sqlc.arg(contacts_since)::BIGINT
  UNION
  SELECT u.id FROM users u
  LEFT JOIN user_group_members m ON m.user_id = u.id
  LEFT JOIN user_group_tariffs gt ON gt.tariff_id = u.tariff_id
  LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
             WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)) g
    ON g.user_id = u.id
  WHERE sqlc.arg(by_segment)::BOOLEAN
    AND (cardinality(sqlc.arg(tariffs)::BIGINT[]) = 0 OR u.tariff_id = ANY(sqlc.arg(tariffs)::BIGINT[]))
    AND (cardinality(sqlc.arg(groups)::BIGINT[]) = 0 OR COALESCE(m.group_id, gt.group_id) = ANY(sqlc.arg(groups)::BIGINT[]))
    AND (cardinality(sqlc.arg(folders)::BIGINT[]) = 0 OR u.folder_id = ANY(sqlc.arg(folders)::BIGINT[]))
    AND (cardinality(sqlc.arg(tags)::TEXT[]) = 0 OR u.tags::JSONB ?| sqlc.arg(tags)::TEXT[])
    AND (cardinality(sqlc.arg(segment_states)::TEXT[]) = 0 OR CASE
      WHEN u.status = 'disabled' THEN 'disabled'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
      WHEN u.traffic_limit <= u.used_up + u.used_down AND g.user_id IS NULL THEN 'limited'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT + sqlc.arg(expiring_within)::BIGINT THEN 'expiring'
      ELSE 'active' END = ANY(sqlc.arg(segment_states)::TEXT[]))
    AND (cardinality(sqlc.arg(annotations)::TEXT[]) = 0 OR sqlc.arg(annotations)::TEXT[] <@ ARRAY(
      SELECT a.iid || ':x.' || split_part(i.ref, '/', 1) || '.' || a.key || '=' || a.value
      FROM addon_annotations a JOIN addon_installs i ON i.iid = a.iid
      WHERE a.user_id = u.id AND i.state <> 'removed'))
)
SELECT o.id FROM open_users o WHERE o.id = ANY(sqlc.arg(ids)::BIGINT[]) ORDER BY o.id;

-- name: CountOpenUsersByPlace :many
-- How many open users each folder (0: none) and group (0: none; a user's own, or its tariff's) hold
-- together, own_group telling those whose group is their own.
WITH open_users AS (
  SELECT u.id FROM users u WHERE sqlc.arg(all_users)::BOOLEAN
  UNION
  SELECT u.id FROM addon_object_access o JOIN users u ON u.id = o.object_id::BIGINT
  WHERE o.iid = sqlc.arg(own_iid)::TEXT AND o.kind = 'user' AND o.source = 'own'
  UNION
  SELECT l.user_id FROM addon_contacts c JOIN tg_links l ON l.tg_id = c.tg_id
  WHERE c.iid = sqlc.arg(contacts_iid)::TEXT AND c.last_at >= sqlc.arg(contacts_since)::BIGINT
  UNION
  SELECT u.id FROM users u
  LEFT JOIN user_group_members m ON m.user_id = u.id
  LEFT JOIN user_group_tariffs gt ON gt.tariff_id = u.tariff_id
  LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
             WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)) g
    ON g.user_id = u.id
  WHERE sqlc.arg(by_segment)::BOOLEAN
    AND (cardinality(sqlc.arg(tariffs)::BIGINT[]) = 0 OR u.tariff_id = ANY(sqlc.arg(tariffs)::BIGINT[]))
    AND (cardinality(sqlc.arg(groups)::BIGINT[]) = 0 OR COALESCE(m.group_id, gt.group_id) = ANY(sqlc.arg(groups)::BIGINT[]))
    AND (cardinality(sqlc.arg(folders)::BIGINT[]) = 0 OR u.folder_id = ANY(sqlc.arg(folders)::BIGINT[]))
    AND (cardinality(sqlc.arg(tags)::TEXT[]) = 0 OR u.tags::JSONB ?| sqlc.arg(tags)::TEXT[])
    AND (cardinality(sqlc.arg(segment_states)::TEXT[]) = 0 OR CASE
      WHEN u.status = 'disabled' THEN 'disabled'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
      WHEN u.traffic_limit <= u.used_up + u.used_down AND g.user_id IS NULL THEN 'limited'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT + sqlc.arg(expiring_within)::BIGINT THEN 'expiring'
      ELSE 'active' END = ANY(sqlc.arg(segment_states)::TEXT[]))
    AND (cardinality(sqlc.arg(annotations)::TEXT[]) = 0 OR sqlc.arg(annotations)::TEXT[] <@ ARRAY(
      SELECT a.iid || ':x.' || split_part(i.ref, '/', 1) || '.' || a.key || '=' || a.value
      FROM addon_annotations a JOIN addon_installs i ON i.iid = a.iid
      WHERE a.user_id = u.id AND i.state <> 'removed'))
)
SELECT COALESCE(users.folder_id, 0)::BIGINT AS folder_id, COALESCE(m.group_id, gt.group_id, 0)::BIGINT AS group_id,
  (m.group_id IS NOT NULL)::BOOLEAN AS own_group, count(*) AS n
FROM open_users
JOIN users ON users.id = open_users.id
LEFT JOIN user_group_members m ON m.user_id = users.id
LEFT JOIN user_group_tariffs gt ON gt.tariff_id = users.tariff_id
GROUP BY 1, 2, 3;

-- name: ListOpenNodeClients :one
-- A page of the open users who went through a node by the id, the newest first, before the id before,
-- and how many there are in all; q as in ListNodeClients.
WITH open_users AS (
  SELECT u.id FROM users u WHERE sqlc.arg(all_users)::BOOLEAN
  UNION
  SELECT u.id FROM addon_object_access o JOIN users u ON u.id = o.object_id::BIGINT
  WHERE o.iid = sqlc.arg(own_iid)::TEXT AND o.kind = 'user' AND o.source = 'own'
  UNION
  SELECT l.user_id FROM addon_contacts c JOIN tg_links l ON l.tg_id = c.tg_id
  WHERE c.iid = sqlc.arg(contacts_iid)::TEXT AND c.last_at >= sqlc.arg(contacts_since)::BIGINT
  UNION
  SELECT u.id FROM users u
  LEFT JOIN user_group_members m ON m.user_id = u.id
  LEFT JOIN user_group_tariffs gt ON gt.tariff_id = u.tariff_id
  LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
             WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)) g
    ON g.user_id = u.id
  WHERE sqlc.arg(by_segment)::BOOLEAN
    AND (cardinality(sqlc.arg(tariffs)::BIGINT[]) = 0 OR u.tariff_id = ANY(sqlc.arg(tariffs)::BIGINT[]))
    AND (cardinality(sqlc.arg(groups)::BIGINT[]) = 0 OR COALESCE(m.group_id, gt.group_id) = ANY(sqlc.arg(groups)::BIGINT[]))
    AND (cardinality(sqlc.arg(folders)::BIGINT[]) = 0 OR u.folder_id = ANY(sqlc.arg(folders)::BIGINT[]))
    AND (cardinality(sqlc.arg(tags)::TEXT[]) = 0 OR u.tags::JSONB ?| sqlc.arg(tags)::TEXT[])
    AND (cardinality(sqlc.arg(segment_states)::TEXT[]) = 0 OR CASE
      WHEN u.status = 'disabled' THEN 'disabled'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
      WHEN u.traffic_limit <= u.used_up + u.used_down AND g.user_id IS NULL THEN 'limited'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT + sqlc.arg(expiring_within)::BIGINT THEN 'expiring'
      ELSE 'active' END = ANY(sqlc.arg(segment_states)::TEXT[]))
    AND (cardinality(sqlc.arg(annotations)::TEXT[]) = 0 OR sqlc.arg(annotations)::TEXT[] <@ ARRAY(
      SELECT a.iid || ':x.' || split_part(i.ref, '/', 1) || '.' || a.key || '=' || a.value
      FROM addon_annotations a JOIN addon_installs i ON i.iid = a.iid
      WHERE a.user_id = u.id AND i.state <> 'removed'))
),
matched AS MATERIALIZED (
  SELECT t.user_id
  FROM user_node_traffic t
  JOIN open_users ON open_users.id = t.user_id
  JOIN users ON users.id = t.user_id
  WHERE t.node_id = sqlc.arg(node_id)::BIGINT AND (sqlc.arg(q)::TEXT = '' OR strpos(lower(users.name), lower(sqlc.arg(q)::TEXT)) > 0)
)
SELECT (SELECT count(*) FROM matched)::BIGINT AS total,
  ARRAY(SELECT p.user_id FROM matched p WHERE p.user_id < sqlc.arg(before)::BIGINT ORDER BY p.user_id DESC LIMIT sqlc.arg(lim)::BIGINT)::BIGINT[] AS ids;

-- name: ListNodeClientsOf :many
-- The users of ids as the clients of a node, in the order of ListOpenNodeClients.
SELECT t.user_id, u.name, t.up, t.down, t.last_seen
FROM user_node_traffic t JOIN users u ON u.id = t.user_id
WHERE t.node_id = sqlc.arg(node_id) AND t.user_id = ANY(sqlc.arg(ids)::BIGINT[])
ORDER BY t.user_id DESC;

-- name: ListOpenTorrentHits :many
-- ListTorrentHits of the open users alone.
WITH open_users AS (
  SELECT u.id FROM users u WHERE sqlc.arg(all_users)::BOOLEAN
  UNION
  SELECT u.id FROM addon_object_access o JOIN users u ON u.id = o.object_id::BIGINT
  WHERE o.iid = sqlc.arg(own_iid)::TEXT AND o.kind = 'user' AND o.source = 'own'
  UNION
  SELECT l.user_id FROM addon_contacts c JOIN tg_links l ON l.tg_id = c.tg_id
  WHERE c.iid = sqlc.arg(contacts_iid)::TEXT AND c.last_at >= sqlc.arg(contacts_since)::BIGINT
  UNION
  SELECT u.id FROM users u
  LEFT JOIN user_group_members m ON m.user_id = u.id
  LEFT JOIN user_group_tariffs gt ON gt.tariff_id = u.tariff_id
  LEFT JOIN (SELECT DISTINCT user_id FROM traffic_grants
             WHERE pool_id IS NULL AND remaining > 0 AND (expires_at IS NULL OR expires_at > sqlc.arg(now)::BIGINT)) g
    ON g.user_id = u.id
  WHERE sqlc.arg(by_segment)::BOOLEAN
    AND (cardinality(sqlc.arg(tariffs)::BIGINT[]) = 0 OR u.tariff_id = ANY(sqlc.arg(tariffs)::BIGINT[]))
    AND (cardinality(sqlc.arg(groups)::BIGINT[]) = 0 OR COALESCE(m.group_id, gt.group_id) = ANY(sqlc.arg(groups)::BIGINT[]))
    AND (cardinality(sqlc.arg(folders)::BIGINT[]) = 0 OR u.folder_id = ANY(sqlc.arg(folders)::BIGINT[]))
    AND (cardinality(sqlc.arg(tags)::TEXT[]) = 0 OR u.tags::JSONB ?| sqlc.arg(tags)::TEXT[])
    AND (cardinality(sqlc.arg(segment_states)::TEXT[]) = 0 OR CASE
      WHEN u.status = 'disabled' THEN 'disabled'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT THEN 'expired'
      WHEN u.traffic_limit <= u.used_up + u.used_down AND g.user_id IS NULL THEN 'limited'
      WHEN u.expires_at <= sqlc.arg(now)::BIGINT + sqlc.arg(expiring_within)::BIGINT THEN 'expiring'
      ELSE 'active' END = ANY(sqlc.arg(segment_states)::TEXT[]))
    AND (cardinality(sqlc.arg(annotations)::TEXT[]) = 0 OR sqlc.arg(annotations)::TEXT[] <@ ARRAY(
      SELECT a.iid || ':x.' || split_part(i.ref, '/', 1) || '.' || a.key || '=' || a.value
      FROM addon_annotations a JOIN addon_installs i ON i.iid = a.iid
      WHERE a.user_id = u.id AND i.state <> 'removed'))
)
SELECT h.id, h.user_id, u.name AS user_name, h.node_id, COALESCE(n.name, '') AS node_name, h.ip, h.inbound,
  h.network, h.kind, h.dest, h.hits, h.at, h.banned_until, h.lifted_at
FROM torrent_hits h
JOIN open_users ON open_users.id = h.user_id
JOIN users u ON u.id = h.user_id
LEFT JOIN nodes n ON n.id = h.node_id
WHERE (sqlc.narg(user_id)::BIGINT IS NULL OR h.user_id = sqlc.narg(user_id)::BIGINT)
  AND (sqlc.narg(before)::BIGINT IS NULL OR h.id < sqlc.narg(before)::BIGINT)
ORDER BY h.id DESC
LIMIT sqlc.arg(lim)::INT;

-- name: GetAppReportUser :one
-- The subscription an app's report is of: what the report is judged by as an object (§4.7).
SELECT user_id FROM app_reports WHERE id = $1;
