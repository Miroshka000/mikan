-- name: GetSubConnVersion :one
-- The version of what the subscriptions' clients connect to (migration 0090): the triggers move
-- it with every change of an inbound's connection, an address for clients, a node's address or a
-- group's, and of the panel's own address.
SELECT version FROM sub_conn_version WHERE id = 1;

-- name: BumpSubConnVersion :one
-- Moves the version for a change no trigger sees: a certificate pin of the nodes' links, which
-- lives in files and in what each node says it serves (subsrc's connWatch).
SELECT sub_conn_move()::bigint AS version;
