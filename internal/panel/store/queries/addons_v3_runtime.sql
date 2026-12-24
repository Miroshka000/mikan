-- name: ListAddonRuntimes :many
-- What the panel knows of the processes of iids, with the state and version of each, in one read
-- for a whole list of their health (§12.4). An installation has a row from its first handshake
-- on, or from what the panel has to tell it before. unread_since is when the oldest event of the
-- feed past its cursor came, 0 for none and for an installation without the events lane, whose
-- cursor nothing moves. The cursor passes over events that are not the installation's as it polls.
SELECT i.state, i.version, COALESCE(u.created_at, 0)::BIGINT AS unread_since, sqlc.embed(r)
FROM addon_runtime r
JOIN addon_installs i ON i.iid = r.iid
LEFT JOIN addon_event_cursors c ON c.iid = r.iid AND 'events' = ANY(r.lanes)
LEFT JOIN LATERAL (SELECT e.created_at FROM addon_events e WHERE e.id > c.acked_id ORDER BY e.id LIMIT 1) u ON true
WHERE r.iid = ANY(sqlc.arg(iids)::TEXT[]) AND i.protocol = 3;

-- name: ListAddonControlDue :many
-- What the addons of iids have not been told of yet (§12.3), a row an addon that has anything to
-- hear: grant_rev, the rev of the grant in force when it is past the one the addon has seen,
-- settings_rev, that of its settings when they were saved since it was told of them, and
-- migrate_from, the version its data are of when the build that runs has to move them; 0 and an
-- empty version for nothing. A build an approved update is about to replace moves no data: the
-- host may stop it half way, and the update moves them from the same version; an update suspended
-- before it took over replaces nothing. approved_at is when the build that runs was approved,
-- which tells one move of the data from another.
SELECT d.iid, d.version, d.approved_at, d.grant_rev, d.settings_rev, d.migrate_from
FROM (
  SELECT i.iid, i.version, g.approved_at,
    (CASE WHEN g.rev > r.grant_rev_seen THEN g.rev ELSE 0 END)::BIGINT AS grant_rev,
    r.settings_rev_due AS settings_rev,
    (CASE WHEN r.migrate_from <> i.version AND r.migrate_failures < sqlc.arg(failures_max)::INT
        AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 n WHERE n.iid = i.iid AND n.slot = 'next' AND n.state = 'active')
      THEN r.migrate_from ELSE '' END)::TEXT AS migrate_from
  FROM addon_runtime r
  JOIN addon_installs i ON i.iid = r.iid
  JOIN addon_grants_v3 g ON g.iid = i.iid AND g.slot = 'current'
  WHERE r.iid = ANY(sqlc.arg(iids)::TEXT[]) AND i.protocol = 3
) d
WHERE d.grant_rev > 0 OR d.settings_rev > 0 OR d.migrate_from <> '';

-- name: SetAddonGrantSeen :exec
-- The addon has taken in grant.changed of rev. A later one another process began with meanwhile stays.
UPDATE addon_runtime SET grant_rev_seen = sqlc.arg(rev) WHERE iid = sqlc.arg(iid) AND grant_rev_seen < sqlc.arg(rev);

-- name: SetAddonSettingsDue :exec
-- The settings of iid were saved as rev: the addon has to hear of it. Goes into the transaction
-- that saves them, so neither commits without the other.
INSERT INTO addon_runtime (iid, settings_rev_due) VALUES (sqlc.arg(iid), sqlc.arg(rev))
ON CONFLICT (iid) DO UPDATE SET settings_rev_due = EXCLUDED.settings_rev_due;

-- name: ClearAddonSettingsDue :exec
-- The addon has heard of its settings of rev. Those saved since are due still.
UPDATE addon_runtime SET settings_rev_due = 0 WHERE iid = sqlc.arg(iid) AND settings_rev_due = sqlc.arg(rev);

-- name: PlanAddonMigration :exec
-- An update or a rollback of iid was approved, in this transaction: its build moves the addon's
-- data from the version that runs. While a move to that one has not finished, the data are of the
-- version before still, and the new build moves them from there, with failures of its own.
INSERT INTO addon_runtime (iid, migrate_from)
SELECT i.iid, i.version FROM addon_installs i WHERE i.iid = sqlc.arg(iid)
ON CONFLICT (iid) DO UPDATE SET migrate_failures = 0, migrate_code = '',
  migrate_from = CASE WHEN addon_runtime.migrate_from = '' THEN EXCLUDED.migrate_from ELSE addon_runtime.migrate_from END;

-- name: SetAddonDataVersion :exec
-- The data of iid, a new installation, are of version, one of before v3: its build moves them.
INSERT INTO addon_runtime (iid, migrate_from) VALUES (sqlc.arg(iid), sqlc.arg(version))
ON CONFLICT (iid) DO UPDATE SET migrate_from = EXCLUDED.migrate_from;

-- name: FinishAddonMigration :exec
-- The data of iid, which were of moved_from, are of version now: an update approved meanwhile
-- moves them on from here.
UPDATE addon_runtime SET migrate_from = sqlc.arg(version), migrate_failures = 0, migrate_code = ''
WHERE iid = sqlc.arg(iid) AND migrate_from = sqlc.arg(moved_from);

-- name: FailAddonMigration :one
-- One more failure of the build of version to move iid's data from moved_from, or as many as end
-- it. No row for a build an update has replaced, or is about to: the failures are the update's.
UPDATE addon_runtime r SET migrate_code = sqlc.arg(code),
  migrate_failures = LEAST(r.migrate_failures + sqlc.arg(failures)::INT, sqlc.arg(failures_max)::INT)
FROM addon_installs i
WHERE r.iid = sqlc.arg(iid) AND r.migrate_from = sqlc.arg(moved_from) AND i.iid = r.iid AND i.version = sqlc.arg(version)
  AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 n WHERE n.iid = r.iid AND n.slot = 'next' AND n.state = 'active')
RETURNING r.migrate_failures;

-- name: SaveAddonSession :one
-- A handshake of iid (§12.2) and the rev of the grant its answer told. One of another epoch is
-- another process: it begins with that grant, and what the one before reported of itself goes. The
-- same process makes one on grant.changed itself and whenever its token runs out: the rev is seen
-- once it has taken that item in (SetAddonGrantSeen), or a failure of it would never come again,
-- and a renewal in between would take it away. The last check and the last
-- refusal stay for the admin's card. An installation removed since the handshake keeps none of
-- it (§9.4): installed anew, it counts the revs of its grant from the start. The lock of its row
-- waits for a removal under way. news: the handshake is the first of its epoch, or the first that
-- tells this grant; the row read there is the one before this statement.
INSERT INTO addon_runtime (iid, grant_rev_seen, grant_rev_told, last_session_at, session_epoch, sdk, features, lanes)
SELECT i.iid, sqlc.arg(grant_rev), sqlc.arg(grant_rev), sqlc.arg(at), sqlc.arg(epoch), sqlc.arg(sdk), sqlc.arg(features)::TEXT[], sqlc.arg(lanes)::TEXT[]
FROM addon_installs i
WHERE i.iid = sqlc.arg(iid) AND i.state <> 'removed'
FOR SHARE OF i
ON CONFLICT (iid) DO UPDATE SET
  grant_rev_seen = CASE WHEN addon_runtime.session_epoch = EXCLUDED.session_epoch THEN addon_runtime.grant_rev_seen
    ELSE GREATEST(addon_runtime.grant_rev_seen, EXCLUDED.grant_rev_seen) END,
  grant_rev_told = GREATEST(addon_runtime.grant_rev_told, EXCLUDED.grant_rev_told),
  last_session_at = EXCLUDED.last_session_at, session_epoch = EXCLUDED.session_epoch, sdk = EXCLUDED.sdk,
  features = EXCLUDED.features, lanes = EXCLUDED.lanes,
  reported_status = CASE WHEN addon_runtime.session_epoch = EXCLUDED.session_epoch THEN addon_runtime.reported_status ELSE '' END,
  reported_code = CASE WHEN addon_runtime.session_epoch = EXCLUDED.session_epoch THEN addon_runtime.reported_code ELSE '' END,
  reported_message = CASE WHEN addon_runtime.session_epoch = EXCLUDED.session_epoch THEN addon_runtime.reported_message ELSE '{}' END,
  reported_at = CASE WHEN addon_runtime.session_epoch = EXCLUDED.session_epoch THEN addon_runtime.reported_at ELSE 0 END
RETURNING COALESCE((SELECT was.session_epoch <> addon_runtime.session_epoch OR was.grant_rev_told < addon_runtime.grant_rev_told
  FROM addon_runtime was WHERE was.iid = addon_runtime.iid), true)::BOOL AS news;

-- name: SaveAddonRefusal :exec
-- The code of the last refusal of a handshake of iid, its first one maybe. A removed
-- installation, whose runtime went with it (§9.4), gets none; one that is being removed is waited for.
INSERT INTO addon_runtime (iid, refused_code, refused_at)
SELECT i.iid, sqlc.arg(code), sqlc.arg(at) FROM addon_installs i
WHERE i.iid = sqlc.arg(iid) AND i.protocol = 3 AND i.state <> 'removed'
FOR SHARE OF i
ON CONFLICT (iid) DO UPDATE SET refused_code = EXCLUDED.refused_code, refused_at = EXCLUDED.refused_at;

-- name: SaveAddonReport :one
-- What the addon reports of itself; no row when its last report came later than before, or when a
-- process of a later epoch than epoch has made its handshake: the card is of that one by now. A report
-- from past at, which a clock set back since leaves behind, holds none back. noted: the report
-- changed its status or code, and is among the first lines of an hour of changes, which begins with
-- the first past hour_before; unnoted counts those of the hour before that were not.
UPDATE addon_runtime r SET reported_status = sqlc.arg(status), reported_code = sqlc.arg(code),
  reported_message = sqlc.arg(message)::TEXT::JSONB, reported_at = sqlc.arg(at),
  noted_from = CASE WHEN was.changed AND was.anew THEN sqlc.arg(at) ELSE r.noted_from END,
  noted_changes = CASE WHEN NOT was.changed THEN r.noted_changes WHEN was.anew THEN 1 ELSE r.noted_changes + 1 END
FROM (SELECT w.iid, w.noted_changes,
    (w.reported_status <> sqlc.arg(status) OR w.reported_code <> sqlc.arg(code)) AS changed,
    (w.noted_from <= sqlc.arg(hour_before)::BIGINT OR w.noted_from > sqlc.arg(at)) AS anew
  FROM addon_runtime w WHERE w.iid = sqlc.arg(iid) AND w.session_epoch <= sqlc.arg(epoch)::BIGINT FOR UPDATE) was
WHERE r.iid = was.iid AND (r.reported_at <= sqlc.arg(before)::BIGINT OR r.reported_at > sqlc.arg(at))
RETURNING (was.changed AND r.noted_changes <= sqlc.arg(lines)::INT)::BOOL AS noted,
  (CASE WHEN was.changed AND was.anew THEN GREATEST(was.noted_changes - sqlc.arg(lines)::INT, 0) ELSE 0 END)::INT AS unnoted;

-- name: SaveAddonCheck :exec
UPDATE addon_runtime SET check_status = sqlc.arg(status), check_problems = sqlc.arg(problems)::TEXT::JSONB, check_at = sqlc.arg(at)
WHERE iid = sqlc.arg(iid);
