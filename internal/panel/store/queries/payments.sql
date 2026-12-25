-- name: CreatePayment :one
INSERT INTO payments (provider, payload, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at, term_days, kept_devices)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', $10, $11, $12)
RETURNING *;

-- name: GetPayment :one
SELECT * FROM payments WHERE id = $1;

-- name: GetPaymentByPayload :one
SELECT * FROM payments WHERE payload = $1;

-- name: GetPaymentByExternal :one
SELECT * FROM payments WHERE provider = $1 AND external_id = $2;

-- name: SetPaymentInvoice :exec
UPDATE payments SET external_id = $1, pay_url = $2 WHERE id = $3;

-- name: SetPaymentExternalID :exec
UPDATE payments SET external_id = sqlc.arg(external_id) WHERE id = sqlc.arg(id);

-- name: SetPaymentAmount :execrows
UPDATE payments SET amount = sqlc.arg(amount) WHERE id = sqlc.arg(id) AND status = 'pending';

-- name: MarkPaymentPaid :execrows
UPDATE payments SET status = 'paid', external_id = $1, paid_at = $2
WHERE id = $3 AND status IN ('pending', 'expired');

-- name: MarkPaymentApplied :execrows
UPDATE payments SET status = 'applied', user_id = $1, applied_at = $2, error = ''
WHERE id = $3 AND status = 'paid';

-- name: SetPaymentError :exec
UPDATE payments SET error = $1 WHERE id = $2;

-- name: SetPaymentStatus :execrows
UPDATE payments SET status = sqlc.arg(new_status) WHERE id = sqlc.arg(id) AND status = sqlc.arg(old_status);

-- name: MarkPaymentRefunded :execrows
UPDATE payments SET status = 'refunded', refunded_at = $1 WHERE id = $2 AND status = 'applied';

-- name: MarkLatePromoRefunded :execrows
UPDATE payments SET status = 'refunded', refunded_at = sqlc.arg(refunded_at), error = '' WHERE id = sqlc.arg(id) AND status IN ('pending','expired','paid','failed');

-- name: FindOpenPayment :one
-- user_id 0 asks for an invoice that has no user yet (NULL); payments_tg finds the candidates.
SELECT * FROM payments
WHERE tg_id = $1 AND tariff_id = $2 AND provider = $3 AND kind = $4 AND user_id IS NOT DISTINCT FROM NULLIF(CAST(sqlc.arg(user_id) AS BIGINT), 0)
  AND status = 'pending' AND pay_url <> '' AND created_at > sqlc.arg(since)
ORDER BY id DESC LIMIT 1;

-- name: FindOpenPayments :many
-- The open invoices of the purchase, and its balance payments of just now: a second tap or
-- a retry of the screen gets the payment made, not a second charge. The payment for a new
-- subscription has the one it made once it is applied.
SELECT * FROM payments
WHERE tg_id = sqlc.arg(tg_id) AND tariff_id = sqlc.arg(tariff_id) AND provider = sqlc.arg(provider) AND kind = sqlc.arg(kind)
  AND (user_id IS NOT DISTINCT FROM NULLIF(CAST(sqlc.arg(user_id) AS BIGINT), 0) OR kind = 'new' AND status = 'applied')
  AND (status = 'pending' AND pay_url <> '' AND created_at > sqlc.arg(since)
    OR provider = 'balance' AND status IN ('paid', 'applied') AND created_at > sqlc.arg(repeat_since))
ORDER BY id DESC;

-- name: ListPendingPayments :many
SELECT * FROM payments WHERE status = 'pending' AND created_at > $1 ORDER BY id;

-- name: ListPaidPayments :many
SELECT * FROM payments WHERE status = 'paid' ORDER BY id;

-- name: CountRecentInvoices :one
SELECT count(*) FROM payments WHERE tg_id = $1 AND status IN ('pending', 'paid') AND created_at > $2;

-- name: ExpirePayments :many
-- The next lim invoices nobody paid, expired, each given once: the one that expires it. A row
-- being changed now (paid at this very moment) is left to the next pass. Incomplete web
-- invoices are expired under their checkout lock (web_checkout.sql).
WITH due AS MATERIALIZED (
  SELECT p.id FROM payments p
  WHERE p.status = 'pending' AND p.created_at < sqlc.arg(before)
    AND (p.external_id IS NOT NULL OR p.pay_url <> '' OR NOT starts_with(p.payload, 'web_'))
  ORDER BY p.created_at LIMIT sqlc.arg(lim)::INT
  FOR UPDATE SKIP LOCKED)
UPDATE payments SET status = 'expired' FROM due WHERE payments.id = due.id
RETURNING payments.*;

-- name: ListPayments :many
SELECT sqlc.embed(payments), CAST(COALESCE(users.name, '') AS TEXT) AS user_name, CAST(COALESCE(tg_chats.username, '') AS TEXT) AS tg_username
FROM payments
LEFT JOIN users ON users.id = payments.user_id
LEFT JOIN tg_chats ON tg_chats.tg_id = payments.tg_id
WHERE payments.id < sqlc.arg(before_id)
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR payments.status = sqlc.arg(status))
  AND (CAST(sqlc.arg(provider) AS TEXT) = '' OR payments.provider = sqlc.arg(provider))
  AND (CAST(sqlc.arg(user_id) AS BIGINT) = 0 OR payments.user_id = sqlc.arg(user_id))
ORDER BY payments.id DESC LIMIT CAST(sqlc.arg(lim) AS BIGINT);

-- name: PaymentTotals :many
SELECT currency, count(*) AS n, CAST(COALESCE(sum(amount), 0) AS BIGINT) AS total
FROM payments WHERE status = 'applied' AND applied_at >= $1 GROUP BY currency;

-- name: ListTariffsOnSale :many
SELECT * FROM tariffs WHERE archived = 0 AND on_sale = 1 ORDER BY sort, id;

-- name: SetPaymentRevert :exec
UPDATE payments SET revert = $1 WHERE id = $2;

-- name: CountLaterTariffPayments :one
-- Tariff payments of the user applied after the given one: they build on what it set.
SELECT count(*) FROM payments
WHERE user_id = sqlc.arg(user_id) AND status = 'applied' AND kind IN ('new', 'renew', 'trial') AND id <> sqlc.arg(id)
  AND (applied_at > CAST(sqlc.arg(applied_at) AS BIGINT) OR (applied_at = CAST(sqlc.arg(applied_at) AS BIGINT) AND id > sqlc.arg(id)));

-- name: SetTariffExtraDevices :exec
UPDATE tariffs SET device_price_stars = $1, device_price_rub = $2, device_extra_max = $3, device_price_by_days = $4 WHERE id = $5;

-- name: AddUserExtraDevice :one
-- One more place bought: the limit grows with it, an unlimited one stays unlimited.
-- A set IP limit grows with it too so extra devices do not hit the old IP ceiling.
UPDATE users
SET device_limit = CASE WHEN device_limit IS NULL THEN NULL ELSE device_limit + 1 END,
    ip_limit = CASE WHEN ip_limit IS NULL THEN NULL ELSE ip_limit + 1 END,
    extra_devices = extra_devices + 1, extra_devices_until = sqlc.narg(until), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: TakeUserExtraDevice :one
-- A refunded place goes back; the limit never falls under one.
UPDATE users
SET device_limit = CASE WHEN device_limit IS NULL THEN NULL ELSE GREATEST(device_limit - 1, 1) END,
    ip_limit = CASE WHEN ip_limit IS NULL THEN NULL ELSE GREATEST(ip_limit - 1, 1) END,
    extra_devices = extra_devices - 1, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND extra_devices > 0
RETURNING *;

-- name: SetUserExtraDevices :exec
UPDATE users SET extra_devices = sqlc.arg(extra_devices), extra_devices_until = sqlc.narg(until) WHERE id = sqlc.arg(id);

-- name: ExpireExtraDevices :many
-- Places bought until the end of a term that is over go: the limit falls back by them
-- (never under one), an unlimited one stays unlimited.
UPDATE users
SET device_limit = CASE WHEN device_limit IS NULL THEN NULL ELSE GREATEST(device_limit - extra_devices, 1) END,
    ip_limit = CASE WHEN ip_limit IS NULL THEN NULL ELSE GREATEST(ip_limit - extra_devices, 1) END,
    extra_devices = 0, extra_devices_until = NULL, updated_at = sqlc.arg(now)
WHERE extra_devices > 0 AND extra_devices_until IS NOT NULL AND extra_devices_until <= sqlc.arg(now)
RETURNING id, device_limit;
