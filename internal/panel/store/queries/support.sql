-- name: CreateSupportGrant :one
INSERT INTO support_grants (token_hash, admin_id, level, show_people, terminal_targets, note, created_at, expires_at, extended)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetSupportGrant :one
SELECT * FROM support_grants WHERE id = $1;

-- name: GetSupportGrantByHash :one
SELECT * FROM support_grants WHERE token_hash = $1;

-- name: LatestSupportGrant :one
SELECT * FROM support_grants ORDER BY id DESC LIMIT 1;

-- name: LiveSupportGrants :many
SELECT * FROM support_grants WHERE revoked_at IS NULL AND expires_at > $1 ORDER BY id;

-- name: RevokeSupportGrant :one
-- Ends a live grant; its end is written and told by whoever won this update.
UPDATE support_grants SET revoked_at = sqlc.arg(now), ended_noted_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL AND expires_at > sqlc.arg(now)
RETURNING *;

-- name: ExpireSupportGrants :many
-- Grants whose time ran out and whose end nobody wrote down yet.
UPDATE support_grants SET ended_noted_at = sqlc.arg(now)
WHERE revoked_at IS NULL AND ended_noted_at IS NULL AND expires_at <= sqlc.arg(now)
RETURNING *;

-- name: EnterSupportGrant :execrows
-- The one browser entry a link allows: 0 rows means it was used, revoked or has expired.
UPDATE support_grants SET entered_at = sqlc.arg(now), last_used_at = sqlc.arg(now), last_ip = sqlc.arg(ip)
WHERE id = sqlc.arg(id) AND entered_at IS NULL AND revoked_at IS NULL AND expires_at > sqlc.arg(now);

-- name: SeeSupportOperator :execrows
-- 1 row for the first sign of the operator, which the admin is told once.
UPDATE support_grants SET operator_seen_at = $2 WHERE id = $1 AND operator_seen_at IS NULL;

-- name: TouchSupportGrant :exec
UPDATE support_grants SET last_used_at = sqlc.arg(now), last_ip = sqlc.arg(ip)
WHERE id = sqlc.arg(id) AND (last_used_at IS NULL OR last_used_at < sqlc.arg(older_than));

-- name: DeleteSupportSessions :execrows
DELETE FROM sessions WHERE support_grant_id = $1;

-- name: SupportAudit :many
-- What the grant's operator did and what happened to the grant: the lines whose actor is
-- "support:<id>" (audit.ActorSupport) and the grant's own lines. What the pages of addons called
-- is SupportPageCalls': the pages call by themselves and would leave no room for the rest.
SELECT * FROM audit_log
WHERE action <> 'addon.page_call'
  AND ((target_type = 'support_grant' AND target_id = sqlc.arg(grant_id)::text)
    OR details LIKE '%"actor":"support:' || sqlc.arg(grant_id)::text || '"%')
ORDER BY id DESC
LIMIT CAST(sqlc.arg(lim) AS BIGINT);

-- name: SupportPageCalls :many
-- The calls the pages of addons made under the grant, by method, the latest first.
SELECT COALESCE(target_id, '')::text AS iid,
       COALESCE(details::json->>'page', '')::text AS page,
       COALESCE(details::json->>'method', '')::text AS method,
       SUM((details::json->>'calls')::bigint)::bigint AS calls,
       MAX((details::json->>'last_at')::bigint)::bigint AS last_at
FROM audit_log
WHERE action = 'addon.page_call' AND starts_with(details, '{"actor":"support:' || sqlc.arg(grant_id)::text || '",')
GROUP BY 1, 2, 3
ORDER BY 5 DESC, 1, 2, 3
LIMIT CAST(sqlc.arg(lim) AS BIGINT);

-- name: CountSupportPageCall :execrows
-- One more call in the line that began after since with the same head, its details up to the number
-- of calls (api.pageCallDetails). 0 rows: there is none.
UPDATE audit_log SET details = sqlc.arg(head)::text || '"calls":' || ((details::json->>'calls')::bigint + 1) || ',"last_at":' || sqlc.arg(now)::bigint || '}'
WHERE id = (SELECT line.id FROM audit_log line
            WHERE line.ts > sqlc.arg(since) AND line.action = 'addon.page_call' AND line.target_id = sqlc.arg(iid)::text
              AND COALESCE(line.ip, '') = sqlc.arg(ip)::text AND starts_with(line.details, sqlc.arg(head)::text)
            ORDER BY line.id DESC LIMIT 1);

-- name: SupportPageCallLines :one
-- How many lines the calls of actor from the pages of an addon began after since.
SELECT count(*) FROM audit_log
WHERE ts > sqlc.arg(since) AND action = 'addon.page_call' AND target_id = sqlc.arg(iid)::text
  AND starts_with(details, '{"actor":"' || sqlc.arg(actor)::text || '",');

-- name: PruneSupportGrants :execrows
-- Grants that ended before the cut are forgotten (the journal keeps what they did).
DELETE FROM support_grants WHERE (revoked_at IS NOT NULL AND revoked_at < $1) OR (revoked_at IS NULL AND expires_at < $1);
