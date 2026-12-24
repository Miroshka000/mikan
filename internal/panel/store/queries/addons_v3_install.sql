-- name: LockAddonInstalling :exec
-- One installation or update of an addon of v3 is approved at a time: each takes an iid and may
-- take what one installation alone holds, as the bot (addons/v3install).
SELECT pg_advisory_xact_lock(hashtextextended('mikan-addon-install', 0));

-- name: AddAddonManifest :exec
-- Keeps the manifest of a version. One kept already stays as it is, and so does another manifest
-- signed as the same version (addon_manifests_signed_version): HoldAddonManifest does not find
-- this one then.
INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT DO NOTHING;

-- name: HoldAddonManifest :one
-- Holds a manifest until the transaction refers to it, so that the sweep passes over it
-- (PruneAddonManifests).
SELECT sha256 FROM addon_manifests WHERE sha256 = $1 FOR SHARE;

-- name: AddonHolderBesides :one
-- The installation besides iid that has scope in a slot of its grant, suspended or not: of a scope
-- one installation alone holds (§4.2).
SELECT g.iid FROM addon_grants_v3 g
JOIN addon_installs i ON i.iid = g.iid
WHERE i.protocol = 3 AND g.iid <> sqlc.arg(iid)::TEXT AND g.permissions ? sqlc.arg(scope)::TEXT
ORDER BY g.iid LIMIT 1;

-- name: AddonIIDInstalled :one
-- Whether iid is an installation's of addon_installs, a removed one's in its 30 days too: an addon
-- of v1 or v2 under it would share its KV.
SELECT EXISTS (SELECT 1 FROM addon_installs WHERE iid = $1) AS installed;

-- name: AddAddonInstall :exec
INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, source_id,
  repo_id, owner_id, state, created_at, updated_at)
VALUES ($1, $2, $3, $4, 3, $5, $6, sqlc.arg(manifest_sha256)::TEXT, $7, $8, sqlc.narg(repo_id), sqlc.narg(owner_id), 'installing',
  sqlc.arg(at), sqlc.arg(at));

-- name: GetAddonInstallRow :one
SELECT * FROM addon_installs WHERE iid = $1;

-- name: TakeBackAddonInstall :exec
-- A removed installation the pair installs again within its 30 days (§9.4): the row takes the new
-- version, its KV and the key of the handles stay.
UPDATE addon_installs SET tier = $2, protocol = 3, version = $3, digest = $4, manifest_sha256 = sqlc.arg(manifest_sha256)::TEXT,
  source_kind = $5, source_id = $6, repo_id = sqlc.narg(repo_id), owner_id = sqlc.narg(owner_id), state = 'installing',
  state_reason = '', updated_at = sqlc.arg(at), removed_at = NULL
WHERE iid = $1 AND state = 'removed';

-- name: SetAddonWaitingBuild :exec
-- The build of an installation the panel moved from v2 that no grant approves yet: the admin takes the
-- version of now, which may be a later one, or that approval is undone.
UPDATE addon_installs i SET version = sqlc.arg(version), digest = sqlc.arg(digest),
  manifest_sha256 = sqlc.arg(manifest_sha256)::TEXT, updated_at = sqlc.arg(at)
WHERE i.iid = sqlc.arg(iid) AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.iid = i.iid AND g.slot = 'current');

-- name: DropAddonInstalling :exec
-- An installation the host did not take, with all that refers to it.
DELETE FROM addon_installs WHERE iid = $1 AND state = 'installing';

-- name: ReturnAddonRemoved :exec
-- TakeBackAddonInstall undone: the row is removed again, from the time it was. Its source may be
-- gone by now.
UPDATE addon_installs SET tier = $2, protocol = $3, version = $4, digest = $5, manifest_sha256 = $6, source_kind = $7,
  source_id = (SELECT s.id FROM addon_sources s WHERE s.id = sqlc.narg(source_id)::BIGINT), repo_id = sqlc.narg(repo_id),
  owner_id = sqlc.narg(owner_id), state = 'removed', state_reason = $8, updated_at = $9, removed_at = $10
WHERE iid = $1 AND state = 'installing';

-- name: GetAddonGrantSlot :one
SELECT * FROM addon_grants_v3 WHERE iid = $1 AND slot = $2;

-- name: PutBackAddonGrantSlot :exec
-- The slot as it was before an approval the host did not take, with a rev of its own: the addon may
-- have seen that of the approval.
INSERT INTO addon_grants_v3 (iid, slot, rev, state, suspend_reason, suspended_at, suspended_by, digest, manifest_sha256,
  consent_sha256, permissions, segments, contacts_window_days, denied_optional, inactive, events, ui_bundle,
  payment_provider, approval, approved_by, approved_at, approved_epoch, dev_until)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, sqlc.arg(permissions)::TEXT::JSONB, sqlc.arg(segments)::TEXT::JSONB, $11, $12,
  sqlc.arg(inactive)::TEXT::JSONB, $13, $14, $15, sqlc.arg(approval), $16, $17, $18, $19)
ON CONFLICT (iid, slot) DO UPDATE SET rev = EXCLUDED.rev, asked_rev = NULL, state = EXCLUDED.state, suspend_reason = EXCLUDED.suspend_reason,
  suspended_at = EXCLUDED.suspended_at, suspended_by = EXCLUDED.suspended_by, digest = EXCLUDED.digest,
  manifest_sha256 = EXCLUDED.manifest_sha256, consent_sha256 = EXCLUDED.consent_sha256, permissions = EXCLUDED.permissions,
  segments = EXCLUDED.segments, contacts_window_days = EXCLUDED.contacts_window_days, denied_optional = EXCLUDED.denied_optional,
  inactive = EXCLUDED.inactive, events = EXCLUDED.events, ui_bundle = EXCLUDED.ui_bundle,
  payment_provider = EXCLUDED.payment_provider, approval = EXCLUDED.approval, approved_by = EXCLUDED.approved_by,
  approved_at = EXCLUDED.approved_at, approved_epoch = EXCLUDED.approved_epoch, dev_until = EXCLUDED.dev_until;

-- name: GetAddonMigration :one
SELECT migrate_from, migrate_failures, migrate_code FROM addon_runtime WHERE iid = $1;

-- name: PutBackAddonMigration :exec
-- PlanAddonMigration undone.
UPDATE addon_runtime SET migrate_from = $2, migrate_failures = $3, migrate_code = $4 WHERE iid = $1;
