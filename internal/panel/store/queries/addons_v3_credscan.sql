-- name: CredscanSecrets :many
-- The panel's secrets a credential scan (addons/credscan) compares values with, in one round
-- trip. The settings that hold one come whole (setting_keys); of the tables come only the rows
-- whose secret is one of the words the values hold, whose key's hash is one of theirs (hashes:
-- the hex sha256 of a key, as api_keys keeps it), or whose certificate is pinned by a node's
-- join key in them (pins). users and legacy_sub_tokens grow with the panel: their unique
-- indexes answer = ANY. A legacy key of a signed link ("name:…", "id:…") is no word: a word
-- has no colon. source names where a row comes from.
SELECT 'settings'::TEXT AS source, s.key AS name, s.value AS secret
FROM settings s WHERE s.key = ANY(sqlc.arg(setting_keys)::TEXT[])
UNION ALL
SELECT 'api_keys', '', k.hash FROM api_keys k WHERE k.hash = ANY(sqlc.arg(hashes)::TEXT[])
UNION ALL
SELECT 'webhook_endpoints', '', w.secret FROM webhook_endpoints w WHERE w.secret = ANY(sqlc.arg(words)::TEXT[])
UNION ALL
SELECT 'users', '', u.sub_token FROM users u WHERE u.sub_token = ANY(sqlc.arg(words)::TEXT[])
UNION ALL
SELECT 'legacy_sub_tokens', '', l.token FROM legacy_sub_tokens l WHERE l.token = ANY(sqlc.arg(words)::TEXT[])
UNION ALL
SELECT 'nodes', '', n.cert_sha256 FROM nodes n WHERE n.cert_sha256 <> '' AND n.cert_sha256 = ANY(sqlc.arg(pins)::TEXT[]);
