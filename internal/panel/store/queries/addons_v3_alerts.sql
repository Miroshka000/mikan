-- name: AddAddonAlert :execrows
-- An alert of iid and the end of its oldest: each installation has the last 200 (§8.8). It waits for
-- the admin's channels while he lets them go there. The lock on the installation has it wait for a
-- removal under way, which takes the alerts along: no row then, nor for one that is gone.
WITH trimmed AS (
  DELETE FROM addon_alerts a WHERE a.iid = sqlc.arg(iid)
    AND a.id <= (SELECT o.id FROM addon_alerts o WHERE o.iid = sqlc.arg(iid) ORDER BY o.id DESC OFFSET 199 LIMIT 1)
)
INSERT INTO addon_alerts (iid, level, text, at, waiting)
SELECT i.iid, sqlc.arg(level)::TEXT, sqlc.arg(text)::TEXT, sqlc.arg(at)::BIGINT, i.alerts_out
FROM addon_installs i WHERE i.iid = sqlc.arg(iid) AND i.protocol = 3 AND i.state <> 'removed' FOR SHARE;

-- name: ListAddonAlerts :many
-- The alerts of an installation, the latest first.
SELECT id, level, text, at, seen_at FROM addon_alerts WHERE iid = $1 ORDER BY id DESC LIMIT 200;

-- name: GetAddonAlertsOut :one
SELECT alerts_out FROM addon_installs WHERE iid = $1 AND protocol = 3 AND state <> 'removed';

-- name: SetAddonAlertsOut :execrows
-- Whether the alerts of iid go to the admin's channels: no row when they did, or did not, already.
UPDATE addon_installs SET alerts_out = sqlc.arg(alerts_out)
WHERE iid = sqlc.arg(iid) AND protocol = 3 AND state <> 'removed' AND alerts_out <> sqlc.arg(alerts_out);

-- name: DropWaitingAddonAlerts :exec
-- None of the alerts of iid kept so far goes to the admin's channels any more.
UPDATE addon_alerts SET waiting = FALSE WHERE iid = $1 AND waiting;

-- name: MarkAddonAlertsSeen :exec
-- The admin saw the alerts of iid up to upto: one that came since stays unread.
UPDATE addon_alerts SET seen_at = sqlc.arg(at)::BIGINT WHERE iid = sqlc.arg(iid) AND id <= sqlc.arg(upto) AND seen_at IS NULL;

-- name: CountUnreadAddonAlerts :many
SELECT iid, count(*) AS unread FROM addon_alerts WHERE seen_at IS NULL GROUP BY iid ORDER BY iid;

-- name: TakeWaitingAddonAlerts :many
-- The alerts that wait for the admin's channels, but for those of held: they wait no longer.
WITH taken AS (
  UPDATE addon_alerts SET waiting = FALSE WHERE waiting AND NOT iid = ANY(sqlc.arg(held)::TEXT[]) RETURNING id, iid, level, text
)
SELECT id, iid, level, text FROM taken ORDER BY iid, id;
