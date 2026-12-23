-- name: GetOpenAddonQuestion :one
-- The question of the kind about the subscription, or to the account about its balance: there is one
-- at a time of either.
SELECT * FROM addon_questions
WHERE kind = sqlc.arg(kind) AND (user_id = sqlc.arg(user_id)::BIGINT OR kind = 'balance_invoice' AND chat_id = sqlc.arg(chat_id)::BIGINT)
ORDER BY id LIMIT 1;

-- name: GetAddonQuestionByNonce :one
SELECT * FROM addon_questions WHERE nonce_sha256 = $1;

-- name: AddAddonQuestion :one
-- No row when there is one GetOpenAddonQuestion gives.
INSERT INTO addon_questions (nonce_sha256, kind, iid, user_id, chat_id, to_tg_id, request, created_at, expires_at)
VALUES (sqlc.arg(nonce_sha256), sqlc.arg(kind), sqlc.narg(iid), sqlc.narg(user_id), sqlc.arg(chat_id), sqlc.narg(to_tg_id),
  sqlc.arg(request), sqlc.arg(created_at), sqlc.arg(expires_at))
ON CONFLICT DO NOTHING
RETURNING id;

-- name: SetAddonQuestionMessage :exec
UPDATE addon_questions SET message_id = sqlc.arg(message_id)::BIGINT WHERE id = sqlc.arg(id);

-- name: DeleteAddonQuestion :execrows
DELETE FROM addon_questions WHERE id = $1;

-- name: LockAddonAsker :one
-- The installation iid while it may ask by scope, held until the transaction ends: a suspension, a
-- stop or a removal commits before, and then there is no row, or after what the answer does.
SELECT i.iid FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid AND g.slot = 'current'
WHERE i.iid = sqlc.arg(iid) AND i.protocol = 3 AND i.state NOT IN ('stopped', 'crashloop', 'removed')
  AND g.state = 'active' AND g.permissions ? sqlc.arg(scope)::TEXT
FOR SHARE OF i, g;

-- name: AddonTellsNotices :one
-- The installation iid, which holds the bot, works and gets the notices of what to tell the subscribers.
SELECT EXISTS (
  SELECT 1 FROM addon_installs i
  JOIN addon_grants_v3 g ON g.iid = i.iid AND g.slot = 'current'
  WHERE i.iid = sqlc.arg(iid) AND i.protocol = 3 AND i.state NOT IN ('stopped', 'crashloop', 'removed')
    AND g.state = 'active' AND g.permissions ?& ARRAY['bot:holder', 'bot:notices']);

-- name: AddAddonRefusal :exec
INSERT INTO addon_refusals (user_id, tg_id, until) VALUES ($1, $2, $3)
ON CONFLICT (user_id, tg_id) DO UPDATE SET until = EXCLUDED.until;

-- name: IsAddonRefused :one
SELECT EXISTS (SELECT 1 FROM addon_refusals WHERE user_id = sqlc.arg(user_id) AND tg_id = sqlc.arg(tg_id) AND until > sqlc.arg(now)::BIGINT);

-- name: PruneAddonQuestions :execrows
DELETE FROM addon_questions WHERE id IN (
  SELECT q.id FROM addon_questions q WHERE q.expires_at <= sqlc.arg(before)::BIGINT LIMIT sqlc.arg(batch)::INT);

-- name: PruneAddonRefusals :execrows
-- The term is asked of the row that is deleted too: a refusal given anew meanwhile stays.
DELETE FROM addon_refusals WHERE until <= sqlc.arg(now)::BIGINT AND (user_id, tg_id) IN (
  SELECT r.user_id, r.tg_id FROM addon_refusals r WHERE r.until <= sqlc.arg(now)::BIGINT LIMIT sqlc.arg(batch)::INT);
