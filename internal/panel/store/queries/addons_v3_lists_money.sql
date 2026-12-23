-- name: ListOpenPayments :many
-- ListPayments of the payments an addon's grant opens (§4.7): the ones the installation made
-- (made_by), of the accounts that wrote to it (payers_of, as the events of payments go by the payer),
-- and of the subscriptions of open_users; a payment without a subscription is judged by those of its
-- payer. open_users is asked for all and a segment alone (openMoney): an installation's own
-- subscription does not open what others paid for it.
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
SELECT sqlc.embed(payments), CAST(COALESCE(users.name, '') AS TEXT) AS user_name, CAST(COALESCE(tg_chats.username, '') AS TEXT) AS tg_username
FROM payments
LEFT JOIN users ON users.id = payments.user_id
LEFT JOIN tg_chats ON tg_chats.tg_id = payments.tg_id
WHERE payments.id < sqlc.arg(before)::BIGINT
  AND (sqlc.arg(all_users)::BOOLEAN
    OR payments.id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'payment' AND o.source = 'own')
    OR payments.tg_id IN (SELECT c.tg_id FROM addon_contacts c
      WHERE c.iid = sqlc.arg(payers_of)::TEXT AND c.last_at >= sqlc.arg(contacts_since)::BIGINT)
    OR payments.user_id IN (SELECT open_users.id FROM open_users)
    OR (payments.user_id IS NULL AND payments.tg_id IN (
      SELECT l.tg_id FROM open_users JOIN tg_links l ON l.user_id = open_users.id)))
  AND (sqlc.arg(status)::TEXT = '' OR payments.status = sqlc.arg(status)::TEXT)
  AND (sqlc.arg(provider)::TEXT = '' OR payments.provider = sqlc.arg(provider)::TEXT)
  AND (sqlc.arg(user_id)::BIGINT = 0 OR payments.user_id = sqlc.arg(user_id)::BIGINT)
ORDER BY payments.id DESC LIMIT sqlc.arg(lim)::BIGINT;

-- name: ListOpenTopups :many
-- ListTopups of the top-ups an addon's grant opens, as ListOpenPayments; a top-up is an account's, so
-- a segment goes by the subscriptions of the account.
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
SELECT sqlc.embed(t), CAST(COALESCE(ch.username, '') AS TEXT) AS tg_username, CAST(COALESCE(b.amount, 0) AS BIGINT) AS balance
FROM topups t
LEFT JOIN tg_chats ch ON ch.tg_id = t.tg_id
LEFT JOIN balances b ON b.tg_id = t.tg_id
WHERE t.status <> 'draft' AND t.id < sqlc.arg(before)::BIGINT
  AND (sqlc.arg(all_users)::BOOLEAN
    OR t.id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'topup' AND o.source = 'own')
    OR t.tg_id IN (SELECT c.tg_id FROM addon_contacts c
      WHERE c.iid = sqlc.arg(payers_of)::TEXT AND c.last_at >= sqlc.arg(contacts_since)::BIGINT)
    OR t.tg_id IN (SELECT l.tg_id FROM open_users JOIN tg_links l ON l.user_id = open_users.id))
  AND (sqlc.arg(status)::TEXT = '' OR t.status = sqlc.arg(status)::TEXT)
ORDER BY t.id DESC LIMIT sqlc.arg(lim)::BIGINT;

-- name: ListOpenPromoCodes :many
-- The promo codes an addon's grant opens: every one, or those the installation made (made_by).
SELECT * FROM promo_codes
WHERE deleted = 0 AND id < sqlc.arg(before)::BIGINT
  AND (sqlc.arg(every)::BOOLEAN OR id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'promocode' AND o.source = 'own'))
ORDER BY id DESC LIMIT sqlc.arg(lim)::BIGINT;

-- name: CountOpenPromoCodes :one
SELECT count(*) FROM promo_codes
WHERE deleted = 0
  AND (sqlc.arg(every)::BOOLEAN OR id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'promocode' AND o.source = 'own'));

-- name: ListOpenPromoRedemptions :many
-- ListPromoRedemptionsWithCode of the codes ListOpenPromoCodes opens, the deleted ones too: what a
-- code gave stays in its history. q is a client's id or Telegram id whole; a part of the code finds
-- nothing, as an addon is not told the codes (addonRedemptionSearch).
SELECT r.*, c.code FROM promo_redemptions r JOIN promo_codes c ON c.id = r.promo_id
WHERE r.id < sqlc.arg(before)::BIGINT
  AND (sqlc.arg(every)::BOOLEAN OR r.promo_id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'promocode' AND o.source = 'own'))
  AND (sqlc.arg(q)::TEXT = '' OR r.user_id::TEXT = sqlc.arg(q)::TEXT OR r.tg_id::TEXT = sqlc.arg(q)::TEXT)
ORDER BY r.id DESC LIMIT sqlc.arg(lim)::BIGINT;

-- name: CountOpenPromoRedemptions :one
SELECT count(*) FROM promo_redemptions r JOIN promo_codes c ON c.id = r.promo_id
WHERE (sqlc.arg(every)::BOOLEAN OR r.promo_id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'promocode' AND o.source = 'own'))
  AND (sqlc.arg(q)::TEXT = '' OR r.user_id::TEXT = sqlc.arg(q)::TEXT OR r.tg_id::TEXT = sqlc.arg(q)::TEXT);

-- name: OwnPromoStats :one
-- PromoStats, CountPromoCodes and CountActivePromoCodes of the codes the installation made.
WITH own AS (
  SELECT c.* FROM promo_codes c WHERE c.id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'promocode' AND o.source = 'own')
),
applied AS (
  SELECT r.* FROM promo_redemptions r JOIN own ON own.id = r.promo_id WHERE r.status = 'applied'
)
SELECT (SELECT count(*) FROM own WHERE own.deleted = 0)::BIGINT AS promo_codes,
  (SELECT count(*) FROM own WHERE own.deleted = 0 AND own.enabled = 1
    AND (own.starts_at IS NULL OR own.starts_at <= sqlc.arg(now)::BIGINT) AND (own.ends_at IS NULL OR own.ends_at > sqlc.arg(now)::BIGINT)
    AND (own.max_uses IS NULL OR own.used_count < own.max_uses))::BIGINT AS active,
  count(*)::BIGINT AS successful_activations, COALESCE(sum(applied.days), 0)::BIGINT AS bonus_days,
  COALESCE(sum(applied.bytes), 0)::BIGINT AS bonus_bytes, count(applied.payment_id)::BIGINT AS discount_orders,
  COALESCE(sum(applied.discount_amount), 0)::BIGINT AS discount_amount
FROM applied;

-- name: ListOwnCampaigns :many
-- ListCampaigns of the campaigns the installation made.
SELECT * FROM campaigns
WHERE id IN (SELECT o.object_id::BIGINT FROM addon_object_access o
    WHERE o.iid = sqlc.arg(made_by)::TEXT AND o.kind = 'campaign' AND o.source = 'own')
ORDER BY archived, id DESC;

-- name: CampaignArrivalsOf :many
-- CampaignArrivals of the campaigns ids.
SELECT campaign_id, count(*) AS came FROM tg_chats
WHERE campaign_id = ANY(sqlc.arg(ids)::BIGINT[]) AND campaign_at >= sqlc.arg(since)
GROUP BY campaign_id;

-- name: CampaignPaymentsOf :many
-- CampaignPayments of the campaigns ids.
SELECT ch.campaign_id, p.tg_id, p.kind, p.amount, p.currency
FROM payments p JOIN tg_chats ch ON ch.tg_id = p.tg_id
WHERE ch.campaign_id = ANY(sqlc.arg(ids)::BIGINT[]) AND p.status = 'applied' AND p.applied_at >= sqlc.arg(since);
