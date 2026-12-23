-- What goes with an addon's action in the action's own transaction (api.addonAction): the key a
-- retry finds it by, the objects it made, its line of the journal (§4.7, §6.7, §6.9).

-- name: ReserveAddonIdempotency :execrows
-- The key of an action that happens in this transaction, without its answer yet (status 0). It
-- takes the place of an expired row only: a live one is never overwritten, so a repeat of the key
-- cannot change what the first one got. event_id is the event a key evt:<event id>:<n> names, if
-- it does: the key lives until event_expires_at when the installation got that event, and no
-- longer than any other when it did not. It got one its cursor went over and one a delivery is kept
-- of: that opens the event's object (GetDeliveredAddonEvent), and stays when the cursor begins anew.
INSERT INTO addon_idempotency (iid, key, request_sha256, status, body, created_at, expires_at)
SELECT sqlc.arg(iid)::TEXT, sqlc.arg(key)::TEXT, sqlc.arg(request_sha256)::TEXT, 0, ''::BYTEA, sqlc.arg(created_at)::BIGINT,
  CASE WHEN EXISTS (SELECT 1 FROM addon_event_cursors c WHERE c.iid = sqlc.arg(iid)::TEXT
      AND c.floor_id < sqlc.narg(event_id)::BIGINT AND sqlc.narg(event_id)::BIGINT <= c.delivered_id)
      OR EXISTS (SELECT 1 FROM addon_event_deliveries d WHERE d.iid = sqlc.arg(iid)::TEXT AND d.event_id = sqlc.narg(event_id)::BIGINT)
    THEN sqlc.arg(event_expires_at)::BIGINT ELSE sqlc.arg(expires_at)::BIGINT END
ON CONFLICT (iid, key) DO UPDATE SET request_sha256 = EXCLUDED.request_sha256,
  status = EXCLUDED.status, body = EXCLUDED.body, created_at = EXCLUDED.created_at,
  expires_at = EXCLUDED.expires_at
WHERE addon_idempotency.expires_at <= EXCLUDED.created_at;

-- name: FinishAddonIdempotency :execrows
-- The answer of the action that took the key.
UPDATE addon_idempotency SET status = sqlc.arg(status), body = sqlc.arg(body)
WHERE iid = sqlc.arg(iid) AND key = sqlc.arg(key) AND status = 0;

-- name: ReleaseAddonIdempotency :exec
-- The key of an action that was taken back: a retry runs it anew.
DELETE FROM addon_idempotency WHERE iid = sqlc.arg(iid) AND key = sqlc.arg(key) AND status = 0;

-- name: AddonAnswerBytes :one
-- How much the answers kept for an installation take. It reads no answer: the length of one
-- stored aside is in its row.
SELECT COALESCE(sum(octet_length(body)), 0)::BIGINT AS bytes FROM addon_idempotency WHERE iid = $1;

-- name: AddAddonOwnObjects :exec
-- kinds and object_ids go in pairs. An object told of twice is one row.
INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at)
SELECT sqlc.arg(iid)::TEXT, o.kind, o.object_id, 'own', NULL
FROM (SELECT unnest(sqlc.arg(kinds)::TEXT[]) AS kind, unnest(sqlc.arg(object_ids)::TEXT[]) AS object_id) AS o
ON CONFLICT DO NOTHING;

-- name: FillAuditLine :exec
-- The line an action opened, with what its handler says of it.
UPDATE audit_log SET action = sqlc.arg(action), target_type = sqlc.narg(target_type), target_id = sqlc.narg(target_id), details = sqlc.narg(details)
WHERE id = sqlc.arg(id);
