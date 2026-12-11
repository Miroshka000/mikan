-- name: GetSubConnVersion :one
-- The version of what the subscriptions' clients connect to (migration 0090): the triggers move
-- it with every change of an inbound's connection, an address for clients, a node's address or a
-- group's, the servers a tariff or a group of clients chooses, and of the panel's own address.
SELECT version FROM sub_conn_version WHERE id = 1;

-- name: BumpSubConnVersion :one
-- Moves the version for a change no trigger sees: a certificate pin of the nodes' links, which
-- lives in files and in what each node says it serves (subsrc's connWatch).
SELECT sub_conn_move()::bigint AS version;

-- name: GetSubConnUser :one
-- A subscription's user by its token, with the count of the changes of what it may connect to
-- of its own (migration 0100). One statement reads both, so no change of the user's row is
-- left out of the count it goes with: the version of its servers is the count's (subsrc).
SELECT sqlc.embed(users), CAST((SELECT COALESCE(SUM(c.n), 0) FROM sub_conn_users c WHERE c.user_id = users.id) AS BIGINT) AS conn
FROM users WHERE users.sub_token = $1;

-- name: CompactSubConnUsers :execrows
-- The housekeeping's: each client's rows become one row with their sum, which the client's
-- count reads, and the rows of clients that are gone go. Rows added meanwhile stay as they are.
WITH gone AS (
  DELETE FROM sub_conn_users c
  WHERE c.user_id IN (SELECT s.user_id FROM sub_conn_users s GROUP BY s.user_id HAVING COUNT(*) > 1)
     OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id = c.user_id)
  RETURNING c.user_id, c.n
)
INSERT INTO sub_conn_users (user_id, n)
SELECT g.user_id, CAST(SUM(g.n) AS BIGINT) FROM gone g
WHERE EXISTS (SELECT 1 FROM users u WHERE u.id = g.user_id)
GROUP BY g.user_id;
