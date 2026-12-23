-- name: GetBalance :one
SELECT amount FROM balances WHERE tg_id = $1;

-- name: CreditBalance :one
INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, $2, $3)
ON CONFLICT (tg_id) DO UPDATE SET amount = balances.amount + EXCLUDED.amount, updated_at = EXCLUDED.updated_at
RETURNING amount;

-- name: DebitBalance :execrows
UPDATE balances SET amount = amount - sqlc.arg(amount), updated_at = sqlc.arg(updated_at)
WHERE tg_id = sqlc.arg(tg_id) AND amount >= sqlc.arg(amount);

-- name: LockBalance :one
-- The balance, held until the transaction ends: what it covers now it covers when it is debited.
SELECT amount FROM balances WHERE tg_id = $1 FOR UPDATE;

-- name: FindBalancePayment :one
-- The payment from the balance for this very purchase made just now: a paid one, else one that waits for
-- its charge, which an invoice makes in a transaction of its own. The payment for a new subscription
-- has the one it made once it is applied. after: a paid one counts only when it is newer, as the buyer
-- was told of the price with those up to it made.
SELECT * FROM payments
WHERE tg_id = sqlc.arg(tg_id) AND provider = 'balance' AND kind = sqlc.arg(kind) AND created_at > sqlc.arg(since)
  AND (kind IN ('new', 'trial') OR user_id IS NOT DISTINCT FROM sqlc.narg(user_id)::BIGINT)
  AND tariff_id IS NOT DISTINCT FROM sqlc.narg(tariff_id)::BIGINT AND package_id IS NOT DISTINCT FROM sqlc.narg(package_id)::BIGINT
  AND term_days IS NOT DISTINCT FROM sqlc.narg(term_days)::BIGINT
  AND (status IN ('paid', 'applied') AND id > sqlc.arg(after)::BIGINT OR status = 'pending' AND amount = sqlc.arg(amount))
ORDER BY (status = 'pending'), id DESC LIMIT 1;

-- name: LastPaymentOf :one
-- The newest payment of the account, 0 for none.
SELECT CAST(COALESCE(max(id), 0) AS BIGINT) AS id FROM payments WHERE tg_id = $1;

-- name: AddBalanceOp :exec
INSERT INTO balance_ops (tg_id, amount, kind, payment_id, topup_id, admin_id, note, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: ListBalanceOps :many
SELECT * FROM balance_ops WHERE tg_id = $1 ORDER BY id DESC LIMIT $2;

-- name: BalanceOpOfPayment :one
SELECT * FROM balance_ops WHERE payment_id = $1 AND kind = $2 LIMIT 1;

-- name: CreateTopup :one
INSERT INTO topups (tg_id, amount, currency, status, created_at) VALUES ($1, $2, $3, 'draft', $4) RETURNING *;

-- name: DraftTopupOf :one
SELECT * FROM topups WHERE tg_id = $1 AND status = 'draft' ORDER BY id DESC LIMIT 1;

-- name: GetAccountTopup :one
SELECT * FROM topups WHERE id = $1 AND tg_id = $2;

-- name: SetTopupAmount :execrows
UPDATE topups SET amount = $1 WHERE id = $2 AND status = 'draft';

-- name: SubmitTopup :execrows
UPDATE topups SET photo = sqlc.arg(photo), photo_unique_id = sqlc.arg(photo_unique_id), status = 'pending', created_at = sqlc.arg(created_at)
WHERE id = sqlc.arg(id) AND status = 'draft' AND amount > 0;

-- name: IsTopupPhotoUsed :one
-- The picture is of another top-up: any of another account, one of tg_id's own unless it was rejected.
SELECT EXISTS (SELECT 1 FROM topups WHERE photo_unique_id <> '' AND photo_unique_id = sqlc.arg(photo_unique_id)::TEXT
  AND (tg_id <> sqlc.arg(tg_id) OR status IN ('pending', 'approved')));

-- name: DropDraftTopups :execrows
DELETE FROM topups WHERE tg_id = sqlc.arg(tg_id) AND status = 'draft' AND (sqlc.arg(id)::BIGINT = 0 OR id = sqlc.arg(id)::BIGINT);

-- name: GetTopup :one
SELECT * FROM topups WHERE id = $1;

-- name: DecideTopup :execrows
UPDATE topups SET status = $1, decided_at = $2, admin_id = $3, reason = $4 WHERE id = $5 AND status = 'pending';

-- name: ListTopups :many
-- before: the page after the one that ended with that id; 0: the first. Each with its
-- account's name in Telegram ('': unknown) and balance now, in the same read.
SELECT sqlc.embed(t), CAST(COALESCE(c.username, '') AS TEXT) AS tg_username, CAST(COALESCE(b.amount, 0) AS BIGINT) AS balance
FROM topups t
LEFT JOIN tg_chats c ON c.tg_id = t.tg_id
LEFT JOIN balances b ON b.tg_id = t.tg_id
WHERE t.status <> 'draft' AND (sqlc.arg(status)::text = '' OR t.status = sqlc.arg(status)::text)
  AND (sqlc.arg(before)::bigint = 0 OR t.id < sqlc.arg(before)::bigint)
ORDER BY t.id DESC LIMIT sqlc.arg(lim);

-- name: CountPendingTopups :one
SELECT count(*) FROM topups WHERE status = 'pending';

-- name: PendingTopupsOf :one
SELECT count(*) FROM topups WHERE tg_id = $1 AND status = 'pending';

-- name: BalanceMoneyHeld :one
-- Money the balances hold in the currency of the config: a balance above zero, a top-up not
-- decided yet, or a balance payment that may still be refunded onto a balance. The currency
-- cannot change under it: the sums carry no currency of their own.
SELECT CAST(EXISTS (SELECT 1 FROM balances WHERE amount > 0)
    OR EXISTS (SELECT 1 FROM topups WHERE status IN ('draft', 'pending') AND amount > 0)
    OR EXISTS (SELECT 1 FROM payments WHERE provider = 'balance' AND status IN ('pending', 'paid', 'applied')) AS BOOLEAN)
  AS held;
