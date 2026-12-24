-- name: LockAdapterSettingsV1 :one
-- What a payment adapter of v1 had saved (the setting addon.<iid>, billing.AddonConfig), for the
-- installation that takes its place: the official adapter of the same id alone, as the provider's key
-- is in it. No row when it had saved nothing, or iid is another addon.
SELECT s.value FROM settings s
JOIN addon_installs i ON s.key = 'addon.' || i.iid
WHERE i.iid = $1 AND i.protocol = 3 AND i.state <> 'removed' AND i.source_kind = 'catalog' AND i.ref = 'getmikan/' || i.iid
FOR UPDATE OF s;

-- name: DropAdapterSettingsV1 :exec
DELETE FROM settings WHERE key = 'addon.' || sqlc.arg(iid)::TEXT;

-- name: PutBackAdapterSettingsV1 :exec
-- DropAdapterSettingsV1 undone. What was found in the setting goes too: the next move finds it again.
WITH found AS (DELETE FROM addon_found_credentials f WHERE f.iid = sqlc.arg(iid)::TEXT AND f.source = 'settings')
INSERT INTO settings (key, value) VALUES ('addon.' || sqlc.arg(iid)::TEXT, sqlc.arg(value))
ON CONFLICT (key) DO NOTHING;
