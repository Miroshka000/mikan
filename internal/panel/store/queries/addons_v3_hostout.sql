-- name: SetAddonHostStopSeen :execrows
-- From now on the state and the grant of iid tell of the host's mark of a stop (v3store.Grants): no
-- row when they did already. An installation may have a mark before its first handshake, which would
-- make the row.
INSERT INTO addon_runtime (iid, host_stop_seen) VALUES (sqlc.arg(iid), sqlc.arg(mark))
ON CONFLICT (iid) DO UPDATE SET host_stop_seen = EXCLUDED.host_stop_seen
WHERE addon_runtime.host_stop_seen <> EXCLUDED.host_stop_seen;

-- name: SetAddonStartFailure :exec
-- The build of version that the host did not bring up, and why (§11.5): the last one alone.
INSERT INTO addon_runtime (iid, failed_version, failed_code, failed_error, failed_at)
VALUES (sqlc.arg(iid), sqlc.arg(version), sqlc.arg(code), sqlc.arg(error), sqlc.arg(at))
ON CONFLICT (iid) DO UPDATE SET failed_version = EXCLUDED.failed_version, failed_code = EXCLUDED.failed_code,
  failed_error = EXCLUDED.failed_error, failed_at = EXCLUDED.failed_at;

-- name: SetAddonGrantRev :exec
-- The grant in force of iid as it was, under a later rev: the host tries no build again under the rev
-- it did not come up with (want_install.rev of host.yaml), so whatever is asked of it next has
-- another one.
UPDATE addon_grants_v3 SET rev = sqlc.arg(rev), asked_rev = NULL WHERE iid = sqlc.arg(iid) AND slot = 'current';
