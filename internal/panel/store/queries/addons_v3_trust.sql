-- name: ListAddonBuildsToJudge :many
-- What the trust scanner judges (app.addonTrust, §2.7): the build of every slot of the grants of the
-- installations of protocol 3, current first, with where the installation comes from, the publisher
-- it belongs to and the key that signed the build. An installation without a grant runs nothing.
SELECT i.iid, i.ref, i.publisher_fp, i.source_kind, i.source_id, g.manifest_sha256, m.version, m.publisher_fp AS signer_fp
FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid
JOIN addon_manifests m ON m.sha256 = g.manifest_sha256
WHERE i.protocol = 3 AND i.state <> 'removed'
ORDER BY i.iid, g.slot;

-- name: ListInstallPublisherManifests :many
-- For each of iids a manifest of its ref signed by the key it belongs to, whose publisher.key is that
-- key: the publisher's doc names the first key of its chain by the fingerprint alone (§2.6). The
-- fingerprint names the key, so whose installation brought the manifest is of no matter.
SELECT DISTINCT ON (i.iid) i.iid, m.body
FROM addon_installs i
JOIN addon_manifests m ON m.ref = i.ref AND m.publisher_fp = i.publisher_fp AND m.publisher_fp <> ''
WHERE i.iid = ANY(sqlc.arg(iids)::TEXT[])
ORDER BY i.iid, m.sha256;

-- name: MoveAddonPublisher :execrows
-- The installation goes over from the publisher's key from_fp to to_fp, which a chain of rotations led
-- to (§2.6), and keeps the keys before to_fp of the chain, former. It stays where it is when it has moved meanwhile, or when an installation of the ref
-- under to_fp exists, a removed one in its 30 days included: a pair is one installation (§2.2).
UPDATE addon_installs i SET publisher_fp = sqlc.arg(to_fp)::TEXT, former_fps = i.former_fps || sqlc.arg(former)::TEXT[], updated_at = sqlc.arg(at)::BIGINT
WHERE i.iid = sqlc.arg(iid)::TEXT AND i.publisher_fp = sqlc.arg(from_fp)::TEXT AND i.state <> 'removed'
  AND NOT EXISTS (SELECT 1 FROM addon_installs o WHERE o.ref = i.ref AND o.publisher_fp = sqlc.arg(to_fp)::TEXT);

-- name: MarkAddonBudgetsTold :many
-- Those of iids whose budget is used up and whose admin has not been told so in this window (§4.6):
-- the mark is set at once, so of two exhaustions one tells, and a restart of the panel tells nobody
-- again. used_scopes are the scopes that spend the budget together, and the mark is on the row of scope,
-- one of them, made here when only another has spent. A budget nothing was spent of was never given.
INSERT INTO addon_budget_use AS u (iid, scope, budget, window_start, used, notified_at)
SELECT i.iid, sqlc.arg(scope)::TEXT, sqlc.arg(budget)::TEXT, sqlc.arg(window_start)::BIGINT, 0, sqlc.arg(at)::BIGINT
FROM addon_installs i
WHERE i.iid = ANY(sqlc.arg(iids)::TEXT[]) AND i.state <> 'removed'
  AND EXISTS (SELECT 1 FROM addon_budget_use s WHERE s.iid = i.iid AND s.scope = ANY(sqlc.arg(used_scopes)::TEXT[])
    AND s.budget = sqlc.arg(budget)::TEXT AND s.window_start = sqlc.arg(window_start)::BIGINT AND s.used > 0)
ORDER BY i.iid
FOR KEY SHARE OF i
ON CONFLICT (iid, scope, budget, window_start) DO UPDATE SET notified_at = EXCLUDED.notified_at
WHERE u.notified_at IS NULL
RETURNING u.iid;
