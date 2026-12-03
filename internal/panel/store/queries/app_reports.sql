-- name: AddAppReport :one
-- A problem report of mikan's own app, its text and logs already cleaned of secrets.
INSERT INTO app_reports (user_id, device_id, at, app, agent, ip, os, os_version, model, text, logs, logs_cut)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING id;

-- name: CountAppReportsSince :one
-- The reports a subscription sent from a moment on: how often it may send one.
SELECT COUNT(*) FROM app_reports WHERE user_id = $1 AND at >= $2;

-- name: LockAppReports :exec
-- The reports of one subscription are counted and kept one transaction at a time: reports it
-- sends together cannot all pass its limits.
SELECT pg_advisory_xact_lock(hashtextextended('mikan-app-reports:' || CAST(sqlc.arg(user_id) AS BIGINT), 0));

-- name: TrimAppReports :execrows
-- A subscription keeps its newest reports only: the older ones past keep go.
DELETE FROM app_reports WHERE user_id = sqlc.arg(user_id)::bigint AND id NOT IN (
  SELECT k.id FROM app_reports k WHERE k.user_id = sqlc.arg(user_id)::bigint ORDER BY k.at DESC, k.id DESC LIMIT sqlc.arg(keep)::bigint);

-- name: ListAppReports :many
-- A subscription's reports, newest first, without their logs: the user's card lists them.
SELECT r.id, r.user_id, r.device_id, r.at, r.app, r.agent, r.ip, r.os, r.os_version, r.model, r.text,
       octet_length(r.logs)::bigint AS logs_size, r.logs_cut, r.seen_at, COALESCE(d.name, '')::text AS device_name
FROM app_reports r LEFT JOIN bound_devices d ON d.id = r.device_id
WHERE r.user_id = $1
ORDER BY r.at DESC, r.id DESC
LIMIT $2;

-- name: GetAppReport :one
SELECT r.id, r.user_id, r.device_id, r.at, r.app, r.agent, r.ip, r.os, r.os_version, r.model, r.text, r.logs,
       r.logs_cut, r.seen_at, COALESCE(d.name, '')::text AS device_name
FROM app_reports r LEFT JOIN bound_devices d ON d.id = r.device_id
WHERE r.id = $1;

-- name: MarkAppReportSeen :exec
-- The admin opened the report: the first time is kept.
UPDATE app_reports SET seen_at = $2 WHERE id = $1 AND seen_at IS NULL;

-- name: DeleteAppReport :execrows
DELETE FROM app_reports WHERE id = $1;

-- name: PruneAppReports :execrows
DELETE FROM app_reports WHERE at < $1;

-- name: PruneAppReportsOver :execrows
-- All the reports together keep their words and logs within size bytes: past it the oldest go,
-- whoever sent them. The lengths come from the values' headers, nothing is read whole.
DELETE FROM app_reports WHERE id IN (
  SELECT r.id FROM (SELECT a.id, SUM(octet_length(a.text) + octet_length(a.logs)) OVER (ORDER BY a.at DESC, a.id DESC) AS total FROM app_reports a) r
  WHERE r.total > sqlc.arg(size)::bigint);

-- name: ListUserKeys :many
-- The keys of a subscription, its own slot's and those of its bound devices: a report is cleaned
-- of them before it is kept.
SELECT s.uuid, s.secret FROM slots s
WHERE s.id IN (SELECT u.slot_id FROM users u WHERE u.id = sqlc.arg(user_id)::bigint AND u.slot_id IS NOT NULL
               UNION SELECT d.slot_id FROM bound_devices d WHERE d.user_id = sqlc.arg(user_id)::bigint);
