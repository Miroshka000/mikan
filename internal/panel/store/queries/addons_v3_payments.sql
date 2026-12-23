-- name: ListAddonPaymentAdapters :many
-- The payment adapters of protocol 3 (§8.14), or the one of iid when it is given: every slot of the
-- grants of those a slot of which takes payments, as which build runs is the host's to say, with
-- whether the admin offers the method and what he saved, of rev 0 for nothing. The catalog alone has
-- them: a slot's payment_provider is the official's. The states are read as they are; a removed one is
-- no method. body is the manifest of the slot, empty for one the caller has among known: a manifest
-- does not change under its sha256.
SELECT i.iid, i.state, g.slot, g.state AS grant_state, g.digest, g.manifest_sha256, g.approved_epoch, g.dev_until, g.payment_provider,
  COALESCE(s.enabled, false)::BOOLEAN AS enabled, COALESCE(s.rev, 0)::BIGINT AS rev, COALESCE(s.values::TEXT, '{}')::TEXT AS saved_values,
  (CASE WHEN m.sha256 = ANY(sqlc.arg(known)::TEXT[]) THEN ''::BYTEA ELSE m.body END)::BYTEA AS body
FROM addon_installs i
JOIN addon_grants_v3 g ON g.iid = i.iid
JOIN addon_manifests m ON m.sha256 = g.manifest_sha256
LEFT JOIN addon_settings_v3 s ON s.iid = i.iid
WHERE i.protocol = 3 AND i.source_kind = 'catalog' AND i.state <> 'removed'
  AND (sqlc.narg(iid)::TEXT IS NULL OR i.iid = sqlc.narg(iid)::TEXT)
  AND EXISTS (SELECT 1 FROM addon_grants_v3 p WHERE p.iid = i.iid AND p.payment_provider)
ORDER BY i.iid, g.slot;

-- name: IsAddonPaymentKnown :one
-- Whether a provider's webhook to iid is to come again rather than be told there is no such address
-- (§8.14): the installation is there in any state but removed, or its move to v3 waits or failed, or
-- an adapter of v1 left its settings, unless the move found the adapter itself long gone.
SELECT (EXISTS (SELECT 1 FROM addon_installs i WHERE i.iid = sqlc.arg(iid)::TEXT AND i.state <> 'removed')
  OR EXISTS (SELECT 1 FROM addon_migrations m WHERE m.iid = sqlc.arg(iid)::TEXT AND m.outcome IN ('pending', 'failed'))
  OR EXISTS (SELECT 1 FROM settings s WHERE s.key = 'addon.' || sqlc.arg(iid)::TEXT)
    AND NOT EXISTS (SELECT 1 FROM addon_migrations m WHERE m.iid = sqlc.arg(iid)::TEXT AND m.outcome = 'leftover'))::BOOLEAN AS known;

-- name: ListAddonsOnV3 :many
-- Which of iids are installed by protocol 3, in any state but removed: a payment method of one of
-- them never goes to the adapter of v1 that may still run under the name.
SELECT iid FROM addon_installs WHERE iid = ANY(sqlc.arg(iids)::TEXT[]) AND protocol = 3 AND state <> 'removed';

-- name: SetAddonPaymentEnabled :execrows
-- The switch of a payment method. It is no save of the form: its rev stays, and so does what the
-- addon knows of its settings.
UPDATE addon_settings_v3 SET enabled = sqlc.arg(enabled) WHERE iid = sqlc.arg(iid);
