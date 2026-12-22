-- name: GetAddonDevModeUntil :one
-- When the developer mode of an admin that is on at now ends (§2.8). An approval reads it in its
-- own transaction, so one that ends meanwhile and the approval cannot both commit.
SELECT until FROM addon_dev_mode WHERE admin_id = sqlc.arg(admin_id) AND until > sqlc.arg(now)::BIGINT;

-- name: PutAddonDevMode :execrows
-- Turns the developer mode of an admin on until until, or extends it. An admin without 2FA gets
-- none: his 2FA may be turned off between the handler's look at it and this statement.
INSERT INTO addon_dev_mode (admin_id, enabled_at, until)
SELECT a.id, sqlc.arg(now)::BIGINT, sqlc.arg(until)::BIGINT FROM admins a
WHERE a.id = sqlc.arg(admin_id) AND a.totp_secret IS NOT NULL
ON CONFLICT (admin_id) DO UPDATE SET enabled_at = EXCLUDED.enabled_at, until = EXCLUDED.until;

-- name: DeleteAddonDevMode :execrows
DELETE FROM addon_dev_mode WHERE admin_id = $1;

-- name: PruneAddonDevModes :many
-- The developer modes over by now, by the logins of their admins.
WITH gone AS (DELETE FROM addon_dev_mode m WHERE m.until <= sqlc.arg(now)::BIGINT RETURNING m.admin_id)
SELECT a.username FROM gone g JOIN admins a ON a.id = g.admin_id ORDER BY a.username;

-- name: LockAddonDevInstalls :many
-- The installations with a slot of the grant approved in the developer mode of admin, or in one
-- over by over, their rows locked until the transaction ends: every change of a grant takes this
-- lock first (LockAddonInstallV3), and those of many installations take them in one order.
SELECT i.iid FROM addon_installs i
WHERE i.iid IN (SELECT g.iid FROM addon_grants_v3 g WHERE g.dev_until IS NOT NULL
  AND (g.approved_by = sqlc.narg(admin)::BIGINT OR g.dev_until <= sqlc.narg(over)::BIGINT))
ORDER BY i.iid
FOR UPDATE;

-- name: ExtendAddonDevGrants :execrows
-- The grants admin approved in his developer mode that still work take the end of the mode he
-- extended. One suspended or past its end stays as it is: a new approval alone brings it back.
UPDATE addon_grants_v3 SET dev_until = sqlc.arg(until)::BIGINT
WHERE dev_until > sqlc.arg(now)::BIGINT AND approved_by = sqlc.arg(admin)::BIGINT AND state = 'active';

-- name: EndAddonDevGrants :many
-- Suspends for dev_mode the slots approved in the developer mode of admin, or in one over by over
-- (§2.8, §4.9): each installation with a slot it suspended, whether the build in force is among
-- them, and the tokens it dropped. A slot suspended already for a reason harder to lift keeps it
-- (replaces are the reasons dev_mode takes the place of), and one approved outside of the mode
-- holds none of its scopes and stays. With the build in force the installation goes to suspended,
-- unless the admin stopped it (§11.4, В14), and its tokens and interactions go.
WITH ended AS (
  UPDATE addon_grants_v3 g SET state = 'suspended', suspend_reason = 'dev_mode', suspended_at = sqlc.arg(at)::BIGINT,
    suspended_by = sqlc.narg(suspended_by)::BIGINT
  WHERE g.dev_until IS NOT NULL AND (g.approved_by = sqlc.narg(admin)::BIGINT OR g.dev_until <= sqlc.narg(over)::BIGINT)
    AND (g.state = 'active' OR (g.suspend_reason = ANY(sqlc.arg(replaces)::TEXT[]) AND g.suspend_reason <> 'dev_mode'))
  RETURNING g.iid, g.slot
), stopped AS (
  UPDATE addon_installs i SET state = 'suspended', state_reason = 'dev_mode', updated_at = sqlc.arg(at)::BIGINT
  FROM ended e WHERE e.iid = i.iid AND e.slot = 'current' AND i.state <> 'stopped'
), tokens AS (
  DELETE FROM addon_tokens t USING ended e WHERE t.iid = e.iid AND e.slot = 'current' RETURNING t.iid
), interactions AS (
  DELETE FROM addon_interactions n USING ended e WHERE n.iid = e.iid AND e.slot = 'current'
)
SELECT e.iid, bool_or(e.slot = 'current')::BOOLEAN AS in_force, (SELECT count(*) FROM tokens t WHERE t.iid = e.iid)::BIGINT AS tokens
FROM ended e GROUP BY e.iid ORDER BY e.iid;

-- name: GetAddonGrantRequest :one
SELECT requested_at, answer FROM addon_grant_requests WHERE iid = $1 AND scope = $2;

-- name: PutAddonGrantRequest :exec
-- A request of the installation for a scope in place of the one before: it waits for an answer.
INSERT INTO addon_grant_requests (iid, scope, why, requested_at)
VALUES (sqlc.arg(iid), sqlc.arg(scope), sqlc.arg(why)::TEXT::JSONB, sqlc.arg(requested_at))
ON CONFLICT (iid, scope) DO UPDATE SET why = EXCLUDED.why, requested_at = EXCLUDED.requested_at, answer = 'pending',
  answered_at = NULL, answered_by = NULL;

-- name: ListAddonGrantRequests :many
-- What the installation asked for, the latest first, for the admin to answer: a row a scope.
SELECT scope, why::TEXT AS why, requested_at, answer, answered_at FROM addon_grant_requests
WHERE iid = $1 ORDER BY requested_at DESC, scope;

-- name: AnswerAddonGrantRequest :execrows
UPDATE addon_grant_requests SET answer = sqlc.arg(answer), answered_at = sqlc.arg(at)::BIGINT, answered_by = sqlc.narg(answered_by)::BIGINT
WHERE iid = sqlc.arg(iid) AND scope = sqlc.arg(scope);

-- name: GetAddonGrantManifest :one
-- The manifest a slot of a grant names, as its author signed it: what the installation may be
-- given is what it asks (§4.8).
SELECT body FROM addon_manifests WHERE sha256 = $1;
