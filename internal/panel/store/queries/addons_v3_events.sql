-- name: ListEventSubjects :many
-- What the subscribers of events are now, for the state an event keeps of its subject
-- (events.SubjectState): the subscriptions user_ids and all those of the accounts tg_ids, each
-- with the account it is linked to (0: none), its group, its own or its tariff's (0: none), and
-- what is left of its main grants, which its state goes by. device_limit is no part of that state:
-- user.updated tells when it changes (domain.UsersBefore). annotations are those AddonObjectInSegment
-- compares, <iid>:x.<ns>.<key>=<value>, by the names a segment of the installation asks for alone: an
-- addon may put kilobytes on a subscription, and each of its events would keep them.
SELECT u.id, COALESCE(l.tg_id, 0)::BIGINT AS tg_id, u.name, u.status, COALESCE(u.tariff_id, 0)::BIGINT AS tariff_id,
  COALESCE(m.group_id, gt.group_id, 0)::BIGINT AS group_id, COALESCE(u.folder_id, 0)::BIGINT AS folder_id, u.tags,
  u.expires_at, u.traffic_limit, u.device_limit, u.used_up, u.used_down,
  COALESCE((SELECT SUM(g.remaining) FROM traffic_grants g WHERE g.user_id = u.id AND g.pool_id IS NULL AND g.remaining > 0
    AND (g.expires_at IS NULL OR g.expires_at > sqlc.arg(now)::BIGINT)), 0)::BIGINT AS grants_left,
  ARRAY(
    SELECT a.iid || ':x.' || split_part(i.ref, '/', 1) || '.' || a.key || '=' || a.value
    FROM addon_annotations a JOIN addon_installs i ON i.iid = a.iid
    WHERE a.user_id = u.id AND i.state <> 'removed'
      AND 'x.' || split_part(i.ref, '/', 1) || '.' || a.key IN (
        SELECT jsonb_object_keys(s.value->'annotations') FROM addon_grants_v3 w CROSS JOIN jsonb_each(w.segments) s
        WHERE w.iid = a.iid AND jsonb_typeof(s.value->'annotations') = 'object')
    ORDER BY 1)::TEXT[] AS annotations
FROM users u
LEFT JOIN tg_links l ON l.user_id = u.id
LEFT JOIN user_group_members m ON m.user_id = u.id
LEFT JOIN user_group_tariffs gt ON gt.tariff_id = u.tariff_id
WHERE u.id = ANY(ARRAY(
  SELECT unnest(sqlc.arg(user_ids)::BIGINT[])
  UNION
  SELECT a.user_id FROM tg_links a WHERE a.tg_id = ANY(sqlc.arg(tg_ids)::BIGINT[])))
ORDER BY u.id;

-- name: StartAddonEventCursor :exec
-- The cursor of an installation at the end of the feed: what came before its grant never
-- reaches it (§7.3). The end is past the newest event pruned as well, or an empty feed would
-- start it at 0 and tell it of a gap at once. restart moves a cursor that is there to the end,
-- its lease dropped and the rights of before with it, for a grant that begins to give events;
-- without it one that is there stays. The deliveries of before go too: an event the cursor is past
-- opens its object no more (§4.1), as its key would be free again after a day.
WITH deliveries AS (DELETE FROM addon_event_deliveries d WHERE d.iid = sqlc.arg(iid) AND sqlc.arg(restart)::BOOLEAN)
INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, updated_at)
SELECT i.iid, n.id, n.id, n.id, sqlc.arg(now)
FROM addon_installs i
CROSS JOIN (SELECT GREATEST((SELECT max(e.id) FROM addon_events e), (SELECT f.pruned_upto FROM addon_feed_state f), 0)::BIGINT AS id) n
WHERE i.iid = sqlc.arg(iid) AND i.state <> 'removed'
ON CONFLICT (iid) DO UPDATE SET floor_id = EXCLUDED.floor_id, acked_id = EXCLUDED.acked_id, delivered_id = EXCLUDED.delivered_id,
  earlier = '[]', lease = NULL, lease_upto = NULL, leased_at = NULL, lease_expires_at = NULL, updated_at = EXCLUDED.updated_at
WHERE sqlc.arg(restart)::BOOLEAN;

-- name: BoundAddonEvents :exec
-- The grant of an installation comes to give more of the feed than rights, the ones it gave
-- until now: what the feed has by now and the installation did not read stays bound by them. The
-- bounds its cursor is past are over. A cursor at the end of the feed has nothing to bound.
UPDATE addon_event_cursors c SET updated_at = sqlc.arg(now),
  earlier = COALESCE((SELECT jsonb_agg(b.v ORDER BY b.n) FROM jsonb_array_elements(c.earlier) WITH ORDINALITY AS b(v, n)
      WHERE (b.v->>'upto')::BIGINT > c.acked_id), '[]')
    || jsonb_build_array(jsonb_build_object('upto', n.id, 'rights', sqlc.arg(rights)::TEXT::JSONB))
FROM (SELECT GREATEST((SELECT max(e.id) FROM addon_events e), (SELECT f.pruned_upto FROM addon_feed_state f), 0)::BIGINT AS id) n
WHERE c.iid = sqlc.arg(iid) AND c.acked_id < n.id;

-- name: LookAtAddonEvents :one
-- Where an installation stands in the feed and where the feed ends, without a lock: most looks
-- of the events lane find nothing new and end here. No row is no such installation, or a
-- removed one; acked_id is NULL before its cursor starts.
SELECT c.acked_id, c.lease_expires_at, (i.handle_key IS NOT NULL)::BOOLEAN AS has_handle_key,
  COALESCE((SELECT max(e.id) FROM addon_events e), 0)::BIGINT AS end_id,
  COALESCE((SELECT f.pruned_upto FROM addon_feed_state f), 0)::BIGINT AS pruned_upto
FROM addon_installs i
LEFT JOIN addon_event_cursors c ON c.iid = i.iid
WHERE i.iid = $1 AND i.state <> 'removed';

-- name: LockAddonEventCursor :one
-- The same under a lock of the cursor until the look ends, so two polls never lease one batch.
-- The installation's row is held first, as a change of its grant holds it before it touches the
-- cursor: neither waits for the other in a circle.
SELECT c.acked_id, c.delivered_id, c.earlier, c.lease_expires_at, i.handle_key,
  COALESCE((SELECT max(e.id) FROM addon_events e), 0)::BIGINT AS end_id,
  COALESCE((SELECT f.pruned_upto FROM addon_feed_state f), 0)::BIGINT AS pruned_upto
FROM addon_installs i
JOIN addon_event_cursors c ON c.iid = i.iid
WHERE i.iid = $1 AND i.state <> 'removed'
FOR KEY SHARE OF i
FOR UPDATE OF c;

-- name: ScanAddonEvents :many
-- One look of an installation at the feed (§7.3): the events of (after, upto], a part of the
-- feed by its primary key, that its grant gives, oldest first. An event passes by the way its
-- type's permission opens subjects: all_types whatever the subject; contact_types when its
-- account wrote to the addon since contacts_since; own_types when the installation made what it
-- is about, a payment or a top-up of payment.* and balance.topup, a code of promo.*, the
-- subscription of the rest; and segments, [{types, tariffs, groups, folders, tags, states, annotations}], when a
-- subscription of its subject was in the predicate as it was written: every list that is not
-- empty must hold, as in AddonObjectInSegment (keep the two alike), and an event that kept no
-- state of its subject is in none. The account of an event of a subscription alone (device.*)
-- is the one its state keeps. given is what passes so; noticed, what the holder of the bot may
-- write to somebody about (§7.5): notice_types, of every reader or of this installation alone, to
-- an account that wrote to the bot and did not block it.
SELECT e.id, e.type, e.user_id, e.tg_id, e.data, e.created_at, e.subject_state, v.given, v.noticed
FROM addon_events e
CROSS JOIN LATERAL (SELECT
  COALESCE(e.iid IS NULL AND (e.type = ANY(sqlc.arg(all_types)::TEXT[])
      OR (e.type = ANY(sqlc.arg(contact_types)::TEXT[]) AND EXISTS (
        SELECT 1 FROM addon_contacts c
        WHERE c.iid = sqlc.arg(iid)::TEXT AND c.tg_id = COALESCE(e.tg_id, (e.subject_state->>'tg_id')::BIGINT)
          AND c.last_at >= sqlc.arg(contacts_since)::BIGINT))
      OR (e.type = ANY(sqlc.arg(own_types)::TEXT[]) AND EXISTS (
        SELECT 1 FROM addon_object_access o
        WHERE o.iid = sqlc.arg(iid)::TEXT AND o.source = 'own'
          AND o.kind = CASE
            WHEN e.type = 'balance.topup' OR (starts_with(e.type, 'payment.') AND e.data::JSONB->>'kind' = 'topup') THEN 'topup'
            WHEN starts_with(e.type, 'payment.') THEN 'payment'
            WHEN starts_with(e.type, 'promo.') THEN 'promocode'
            ELSE 'user' END
          AND o.object_id = CASE
            WHEN e.type = 'balance.topup' THEN e.data::JSONB->>'topup_id'
            WHEN starts_with(e.type, 'payment.') THEN e.data::JSONB->>'payment_id'
            WHEN starts_with(e.type, 'promo.') THEN e.data::JSONB->>'promo_id'
            ELSE e.user_id::TEXT END))
      OR EXISTS (
        SELECT 1 FROM jsonb_array_elements(sqlc.arg(segments)::TEXT::JSONB) g
        CROSS JOIN jsonb_array_elements(e.subject_state->'subscriptions') s
        WHERE g->'types' ? e.type
          AND (g->'tariffs' = '[]' OR g->'tariffs' @> (s->'tariff'))
          AND (g->'groups' = '[]' OR g->'groups' @> (s->'group'))
          AND (g->'folders' = '[]' OR g->'folders' @> (s->'folder'))
          AND (g->'tags' = '[]' OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(g->'tags') t WHERE s->'tags' ? t))
          AND (g->'states' = '[]' OR g->'states' @> (s->'state'))
          AND (g->'annotations' = '[]' OR s->'annotations' @> (g->'annotations')))), false)::BOOLEAN AS given,
  COALESCE(e.type = ANY(sqlc.arg(notice_types)::TEXT[]) AND (e.iid IS NULL OR e.iid = sqlc.arg(iid)::TEXT)
    AND EXISTS (SELECT 1 FROM tg_chats h WHERE h.tg_id = e.tg_id AND h.blocked = 0), false)::BOOLEAN AS noticed) v
WHERE e.id > sqlc.arg(after)::BIGINT AND e.id <= sqlc.arg(upto)::BIGINT AND (v.given OR v.noticed)
ORDER BY e.id
LIMIT sqlc.arg(lim)::INT;

-- name: MoveAddonEventCursor :execrows
-- What a look leaves behind: the cursor past the events that were not the installation's and
-- the lease of the batch it gives, none for no batch. No row: the housekeeping pruned events
-- past start since the look read how far the feed is pruned, so it may have missed them without a
-- gap; it starts over.
UPDATE addon_event_cursors SET acked_id = sqlc.arg(acked_id), delivered_id = GREATEST(delivered_id, sqlc.arg(delivered_id)::BIGINT),
  lease = sqlc.narg(lease), lease_upto = sqlc.narg(lease_upto), leased_at = sqlc.narg(leased_at),
  lease_expires_at = sqlc.narg(lease_expires_at), updated_at = sqlc.arg(now)
WHERE iid = sqlc.arg(iid)
  AND COALESCE((SELECT f.pruned_upto FROM addon_feed_state f), 0) <= sqlc.arg(start)::BIGINT;

-- name: AckAddonEventBatch :one
-- An ack moves the cursor forward alone, and no further than the installation was given; one of
-- the whole batch ends its lease. No row: the cursor is there or past it already.
UPDATE addon_event_cursors SET acked_id = LEAST(sqlc.arg(upto)::BIGINT, delivered_id),
  lease = CASE WHEN sqlc.arg(upto)::BIGINT < lease_upto THEN lease END,
  leased_at = CASE WHEN sqlc.arg(upto)::BIGINT < lease_upto THEN leased_at END,
  lease_expires_at = CASE WHEN sqlc.arg(upto)::BIGINT < lease_upto THEN lease_expires_at END,
  lease_upto = CASE WHEN sqlc.arg(upto)::BIGINT < lease_upto THEN lease_upto END,
  updated_at = sqlc.arg(now)
WHERE iid = sqlc.arg(iid) AND acked_id < LEAST(sqlc.arg(upto)::BIGINT, delivered_id)
RETURNING acked_id, (lease IS NULL)::BOOLEAN AS free;

-- name: GetAddonEventCursor :one
SELECT * FROM addon_event_cursors WHERE iid = $1;

-- name: ExtendAddonEventLease :one
-- The live lease of the installation lives until until, never shorter than it would, and never
-- longer than longest seconds from when it went out. No row: it holds no such lease.
UPDATE addon_event_cursors SET updated_at = sqlc.arg(now),
  lease_expires_at = GREATEST(lease_expires_at, LEAST(sqlc.arg(until)::BIGINT, leased_at + sqlc.arg(longest)::BIGINT))
WHERE iid = sqlc.arg(iid) AND lease = sqlc.arg(lease) AND lease_expires_at > sqlc.arg(now)
RETURNING lease_expires_at::BIGINT AS lease_expires_at;

-- name: AddAddonEventDeliveries :exec
-- The events of a batch as delivered, one statement a batch; an event that comes again keeps its
-- row. One the housekeeping is deleting now is passed over: its foreign key would fail the look.
INSERT INTO addon_event_deliveries (iid, event_id, scope, at)
SELECT sqlc.arg(iid)::TEXT, e.id, t.scope, sqlc.arg(at)::BIGINT
FROM (SELECT unnest(sqlc.arg(event_ids)::BIGINT[]) AS event_id, unnest(sqlc.arg(scopes)::TEXT[]) AS scope) AS t
JOIN addon_events e ON e.id = t.event_id
FOR KEY SHARE OF e SKIP LOCKED
ON CONFLICT (iid, event_id) DO NOTHING;

-- name: GetDeliveredAddonEvent :one
-- An event the installation got, written after since: the feed keeps it a little longer, until
-- the housekeeping's next round, and it opens nothing then.
SELECT d.scope, e.type, e.user_id, e.tg_id
FROM addon_event_deliveries d
JOIN addon_events e ON e.id = d.event_id
WHERE d.iid = $1 AND d.event_id = $2 AND e.created_at > sqlc.arg(since)::BIGINT;

-- name: GetAddonHandleKey :one
SELECT handle_key FROM addon_installs WHERE iid = $1;

-- name: MakeAddonHandleKey :one
-- The key of the installation's handles, made once: no row when it has one already.
UPDATE addon_installs SET handle_key = sqlc.arg(handle_key)::BYTEA WHERE iid = sqlc.arg(iid) AND handle_key IS NULL
RETURNING handle_key;

-- name: AddAddonAccountRefs :exec
-- Whose account each handle stands for: what turns a handle back (§4.7). A handle given before
-- has its row.
INSERT INTO addon_account_refs (iid, ref, tg_id)
SELECT sqlc.arg(iid)::TEXT, t.ref, t.tg_id
FROM (SELECT unnest(sqlc.arg(refs)::TEXT[]) AS ref, unnest(sqlc.arg(tg_ids)::BIGINT[]) AS tg_id) AS t
ON CONFLICT DO NOTHING;

-- name: GetAddonAccountRef :one
SELECT tg_id FROM addon_account_refs WHERE iid = $1 AND ref = $2;
