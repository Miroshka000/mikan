-- name: LockAddonInstallV3 :one
-- The installation of protocol 3 iid, its row locked until the transaction ends. Every change
-- of a grant and every handshake takes this lock before it reads the slots (v3store.Grants):
-- they follow one another in one order, and a handshake sees a suspension that committed
-- before it, or commits before the suspension deletes its token.
SELECT iid FROM addon_installs WHERE iid = $1 AND protocol = 3 FOR UPDATE;

-- name: PutAddonGrantSlot :execrows
-- An approval of a build: the slot whole, active, whatever the slot held before. The manifest
-- is one of the installation's ref signed by its key, or by another key of the publisher's
-- chain of rotations the caller verified (§2.6, chain_fps), or nothing is written: a grant never
-- names another addon's manifest, and another key of the same ref is another addon (T9). An
-- unsigned local manifest has no key, as its installation has none. approved_epoch is the epoch
-- the host runs the installation in by the panel's memory, 0 while it does not know it
-- (v3store.Grants.putSlot).
INSERT INTO addon_grants_v3 (iid, slot, rev, state, suspend_reason, suspended_at, suspended_by, digest, manifest_sha256,
  consent_sha256, permissions, segments, contacts_window_days, denied_optional, inactive, events, ui_bundle,
  payment_provider, approval, approved_by, approved_at, approved_epoch, dev_until)
SELECT i.iid, sqlc.arg(slot), sqlc.arg(rev), 'active', '', NULL, NULL, sqlc.arg(digest), m.sha256,
  sqlc.arg(consent_sha256), sqlc.arg(permissions)::TEXT::JSONB, sqlc.arg(segments)::TEXT::JSONB, sqlc.arg(contacts_window_days),
  sqlc.arg(denied_optional)::TEXT[], sqlc.arg(inactive)::TEXT::JSONB, sqlc.arg(events)::TEXT[], sqlc.arg(ui_bundle),
  sqlc.arg(payment_provider), sqlc.arg(approval), sqlc.narg(approved_by), sqlc.arg(approved_at), sqlc.arg(approved_epoch), sqlc.narg(dev_until)
FROM addon_installs i
JOIN addon_manifests m ON m.sha256 = sqlc.arg(manifest_sha256) AND m.ref = i.ref
  AND (m.publisher_fp = i.publisher_fp OR m.publisher_fp = ANY(sqlc.arg(chain_fps)::TEXT[]))
WHERE i.iid = sqlc.arg(iid)
ON CONFLICT (iid, slot) DO UPDATE SET rev = EXCLUDED.rev, asked_rev = NULL, state = 'active', suspend_reason = '', suspended_at = NULL,
  suspended_by = NULL, digest = EXCLUDED.digest, manifest_sha256 = EXCLUDED.manifest_sha256,
  consent_sha256 = EXCLUDED.consent_sha256, permissions = EXCLUDED.permissions, segments = EXCLUDED.segments,
  contacts_window_days = EXCLUDED.contacts_window_days, denied_optional = EXCLUDED.denied_optional,
  inactive = EXCLUDED.inactive, events = EXCLUDED.events, ui_bundle = EXCLUDED.ui_bundle,
  payment_provider = EXCLUDED.payment_provider, approval = EXCLUDED.approval, approved_by = EXCLUDED.approved_by,
  approved_at = EXCLUDED.approved_at, approved_epoch = EXCLUDED.approved_epoch, dev_until = EXCLUDED.dev_until;

-- name: SetAddonGrantScopes :execrows
-- A new form of a slot's scopes the admin approved (narrowed or raised): its state, build and
-- what the handshake tells of the manifest stay. A raise is an admin's approval, so it names who and
-- when; a narrowing keeps them (NULL) and how the grant came about. The host is asked for the build under
-- the rev it was before, unless the build is to get the bot token now, or to lose it.
UPDATE addon_grants_v3 SET rev = sqlc.arg(rev),
  asked_rev = CASE WHEN (permissions -> 'bot:holder' IS NULL) = (sqlc.arg(permissions)::TEXT::JSONB -> 'bot:holder' IS NULL)
    THEN COALESCE(asked_rev, rev) END,
  consent_sha256 = sqlc.arg(consent_sha256),
  permissions = sqlc.arg(permissions)::TEXT::JSONB, segments = sqlc.arg(segments)::TEXT::JSONB,
  contacts_window_days = sqlc.arg(contacts_window_days), denied_optional = sqlc.arg(denied_optional)::TEXT[],
  events = sqlc.arg(events)::TEXT[], dev_until = sqlc.narg(dev_until),
  approval = CASE WHEN sqlc.narg(approved_at)::BIGINT IS NULL THEN approval ELSE 'admin' END,
  approved_by = COALESCE(sqlc.narg(approved_by), approved_by), approved_at = COALESCE(sqlc.narg(approved_at)::BIGINT, approved_at)
WHERE iid = sqlc.arg(iid) AND slot = sqlc.arg(slot);

-- name: SuspendAddonGrant :many
-- The slots of iid's grant suspended for reason (§4.9, §11.5): both for a reason of the
-- installation, those of the builds a verdict of the trust scanner holds for otherwise. A slot
-- suspended already keeps a reason harder to lift: replaces are the reasons this one takes the
-- place of. One suspended for reason itself stays as it is, its time and who suspended it
-- included: a repeat, as the trust scanner's next pass, changes no row. It gives the slots it
-- changed.
UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = sqlc.arg(reason)::TEXT, suspended_at = sqlc.arg(at)::BIGINT,
  suspended_by = sqlc.narg(suspended_by)
WHERE iid = sqlc.arg(iid) AND slot = ANY(sqlc.arg(slots)::TEXT[])
  AND (state = 'active' OR (suspend_reason = ANY(sqlc.arg(replaces)::TEXT[]) AND suspend_reason <> sqlc.arg(reason)::TEXT))
RETURNING slot, manifest_sha256;

-- name: AddonManifestsSignedBy :many
-- Those of manifests one of keys signed: the builds a revoked key holds for (§2.7). An unsigned
-- manifest has no key, so no key names it.
SELECT sha256 FROM addon_manifests
WHERE sha256 = ANY(sqlc.arg(manifests)::TEXT[]) AND publisher_fp <> '' AND publisher_fp = ANY(sqlc.arg(keys)::TEXT[]);

-- name: GetAddonManifestBuilds :many
-- The ref, version and key of each of manifests: what a verdict of the trust scanner holds for
-- besides the build it judged, its version for revoked and outdated and its key for key_revoked
-- (§2.7), which an approval of another build is checked against (v3store.Grants.Approve).
SELECT sha256, ref, version, publisher_fp FROM addon_manifests WHERE sha256 = ANY(sqlc.arg(manifests)::TEXT[]);

-- name: ResumeAddonGrant :execrows
-- The slots of iid's grant suspended for one of reasons become active again.
UPDATE addon_grants_v3 SET state = 'active', suspend_reason = '', suspended_at = NULL, suspended_by = NULL
WHERE iid = sqlc.arg(iid) AND state = 'suspended' AND suspend_reason = ANY(sqlc.arg(reasons)::TEXT[]);

-- name: SetAddonInstallState :exec
UPDATE addon_installs SET state = sqlc.arg(state), state_reason = sqlc.arg(state_reason), updated_at = sqlc.arg(updated_at)
WHERE iid = sqlc.arg(iid);

-- name: DeleteAddonGrantSlot :exec
DELETE FROM addon_grants_v3 WHERE iid = $1 AND slot = $2;

-- name: MakeAddonGrantNextCurrent :exec
-- The handshake of an update's build: its slot next takes the place of current, which the
-- statement before deleted (the primary key is checked row by row), with rev past both slots':
-- the grant in force never goes back to a rev the addon has seen.
UPDATE addon_grants_v3 SET slot = 'current', rev = sqlc.arg(rev), asked_rev = NULL WHERE iid = sqlc.arg(iid) AND slot = 'next';

-- name: GetAddonManifestVersion :one
-- The version of a manifest, which the host is asked to run a build by.
SELECT version FROM addon_manifests WHERE sha256 = $1;

-- name: SetAddonInstallBuild :one
-- The installation runs the build of its slot current: the version of its manifest, its
-- digest and manifest.
UPDATE addon_installs i SET version = m.version, digest = g.digest, manifest_sha256 = g.manifest_sha256, state = 'running',
  state_reason = '', updated_at = sqlc.arg(updated_at)
FROM addon_grants_v3 g
JOIN addon_manifests m ON m.sha256 = g.manifest_sha256
WHERE i.iid = sqlc.arg(iid) AND g.iid = i.iid AND g.slot = 'current'
RETURNING i.version;

-- name: DeleteAddonInstallData :exec
-- What a removal deletes at once (§9.4) besides the tokens and the interactions: both
-- slots of the grant, the secrets, the kept answers, the budgets spent, the contacts, the
-- objects opened, the requests for scopes, the settings, the alerts, the event cursor with the
-- events delivered and those for it alone, the updates of the bot it held with the messages it knew,
-- the chats granted to it and the runtime. The KV, its annotations of subscriptions, the key of the
-- handles and their refs stay with the row 30 days, and so does the journal of what the addon sent out
-- (addon_egress_log) and of what it did as the bot (addon_bot_use), read and was refused
-- (addon_activity), until their rows' time is up.
WITH grants AS (DELETE FROM addon_grants_v3 g WHERE g.iid = sqlc.arg(iid)),
  secrets AS (DELETE FROM addon_secrets s WHERE s.iid = sqlc.arg(iid)),
  answers AS (DELETE FROM addon_idempotency a WHERE a.iid = sqlc.arg(iid)),
  budgets AS (DELETE FROM addon_budget_use b WHERE b.iid = sqlc.arg(iid)),
  contacts AS (DELETE FROM addon_contacts c WHERE c.iid = sqlc.arg(iid)),
  cursors AS (DELETE FROM addon_event_cursors e WHERE e.iid = sqlc.arg(iid)),
  deliveries AS (DELETE FROM addon_event_deliveries d WHERE d.iid = sqlc.arg(iid)),
  addressed AS (DELETE FROM addon_events v WHERE v.iid = sqlc.arg(iid)::TEXT),
  objects AS (DELETE FROM addon_object_access o WHERE o.iid = sqlc.arg(iid)),
  requests AS (DELETE FROM addon_grant_requests n WHERE n.iid = sqlc.arg(iid)),
  settings AS (DELETE FROM addon_settings_v3 v WHERE v.iid = sqlc.arg(iid)),
  updates AS (DELETE FROM addon_updates u WHERE u.holder_iid = sqlc.arg(iid)),
  messages AS (DELETE FROM addon_bot_messages m WHERE m.iid = sqlc.arg(iid)),
  chats AS (DELETE FROM addon_chat_grants h WHERE h.iid = sqlc.arg(iid)),
  alerts AS (DELETE FROM addon_alerts t WHERE t.iid = sqlc.arg(iid))
DELETE FROM addon_runtime r WHERE r.iid = sqlc.arg(iid);

-- name: RemoveAddonInstall :exec
UPDATE addon_installs SET state = 'removed', state_reason = '', removed_at = sqlc.arg(at)::BIGINT, updated_at = sqlc.arg(at)::BIGINT
WHERE iid = sqlc.arg(iid);

-- name: LockAddonInstallOfPair :one
-- The installation of the pair, any protocol and state, its row locked until the transaction
-- ends: an installation of the pair takes it back or finds the pair installed. An official addon
-- (official) is getmikan's under any key (§2.4), so its installation of protocol 3 is the pair's
-- whatever key it has: one that is not removed first, then that of the very key. So is a removed one of
-- before v3, which had no key; while it is only stopped, the admin says what becomes of it (v3install).
SELECT iid, publisher_fp, state, removed_at FROM addon_installs
WHERE ref = sqlc.arg(ref) AND (publisher_fp = sqlc.arg(publisher_fp) OR (sqlc.arg(official)::BOOLEAN AND (protocol = 3 OR state = 'removed')))
ORDER BY state = 'removed', publisher_fp <> sqlc.arg(publisher_fp), iid
LIMIT 1 FOR UPDATE;

-- name: MoveRemovedAddonPublisher :exec
-- A removed installation of an official addon goes over to the key it is installed anew under.
UPDATE addon_installs SET publisher_fp = sqlc.arg(publisher_fp), updated_at = sqlc.arg(at)::BIGINT
WHERE iid = sqlc.arg(iid) AND state = 'removed';

-- name: TakenAddonIIDs :many
-- The candidates something holds already (§2.2): an installation of any pair, removed ones
-- in their 30 days too (installed), or a namespace of the KV, which v2 and v3 share. What else v1
-- and v2 left holds its id until the move of it is settled (addon_migrations): a grant of v2, an
-- adapter's settings (addon.<id>), an id the host names (host_ids).
SELECT c.iid::TEXT AS iid, EXISTS (SELECT 1 FROM addon_installs i WHERE i.iid = c.iid)::BOOLEAN AS installed
FROM unnest(sqlc.arg(candidates)::TEXT[]) AS c(iid)
WHERE EXISTS (SELECT 1 FROM addon_installs i WHERE i.iid = c.iid)
  OR EXISTS (SELECT 1 FROM addon_kv k WHERE k.addon_id = c.iid)
  OR (NOT EXISTS (SELECT 1 FROM addon_migrations m WHERE m.iid = c.iid AND m.outcome NOT IN ('pending', 'failed'))
    AND (EXISTS (SELECT 1 FROM addon_grants g WHERE g.addon_id = c.iid)
      OR EXISTS (SELECT 1 FROM settings s WHERE s.key = 'addon.' || c.iid)
      OR c.iid = ANY(sqlc.arg(host_ids)::TEXT[])));

-- name: DeleteAddonInstall :exec
-- A removed installation past its 30 days, which the pair installs anew: the cascade takes
-- what refers to it.
DELETE FROM addon_installs WHERE iid = $1 AND state = 'removed';
