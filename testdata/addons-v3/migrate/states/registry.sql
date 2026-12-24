-- Over shop.sql: a bot of the registry that asked its admin for a key of the API and kept it, with other
-- credentials of the panel, wherever an addon may keep one; and webhooks to where addons answered.
INSERT INTO api_keys (id, admin_id, name, prefix, hash, scope, created_at, last_used_at, last_ip) VALUES
  (1, 1, 'subs', left('{{api_key}}', 10), encode(sha256('{{api_key}}'), 'hex'), 'full', 1, 2, '172.18.0.5'),
  (2, 1, 'script', left('{{script_key}}', 10), encode(sha256('{{script_key}}'), 'hex'), 'read', 1, 2, '172.18.0.9'),
  (3, 1, 'crm', left('{{crm_key}}', 10), encode(sha256('{{crm_key}}'), 'hex'), 'full', 1, 2, '198.51.100.7');
INSERT INTO webhook_endpoints (id, name, url, secret, events, enabled, allow_local, created_at, secret_at) VALUES
  (1, 'bridge', 'http://172.18.0.5:8080/hook', '{{hook_secret}}', '{user.created}', true, true, 1, 1),
  (2, 'port', 'http://127.0.0.1:18081/hook', '{{port_secret}}', '{}', true, true, 1, 1),
  (3, 'crm', 'https://198.51.100.7/hook', '{{crm_secret}}', '{}', true, false, 1, 1),
  (4, 'off', 'http://172.18.0.5:8080/off', '{{off_secret}}', '{}', false, true, 1, 1);

INSERT INTO addon_community (addon_id, repo, key) VALUES ('subs', 'github.com/Looks-MM/subs-bot', '{{publisher}}');
INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at) VALUES
  ('subs', '1.4.0', '["bot","kv","users:read","users:write"]', 1, 50);
INSERT INTO addon_grant_keys (addon_id, key, user_id, result, created_at) VALUES ('subs', 'gift-1', 1, '{"days": 3}', 60);
INSERT INTO addon_kv (addon_id, key, value, version, expires_at, updated_at) VALUES
  ('subs', 'config', convert_to('{"panel": {"url": "https://panel.example.com", "key": "{{api_key}}"}, "lang": "ru"}', 'UTF8'), 3, NULL, 1),
  ('subs', 'env', convert_to('API={{api_key}}' || chr(10) || 'HOOK={{hook_secret}}', 'UTF8'), 1, NULL, 1),
  ('subs', 'nested', convert_to(jsonb_build_object('saved', jsonb_build_object('link', 'https://panel.example.com/{{sub_path}}/{{second_sub_token}}')::TEXT)::TEXT, 'UTF8'), 1, NULL, 1),
  ('subs', 'deep', convert_to('happ://add/https%3A%2F%2Fpanel.example.com%2F{{sub_path}}%2F{{sub_token}}', 'UTF8'), 1, NULL, 1),
  ('subs', 'user:{{sub_token}}', convert_to('{"tg": 1001}', 'UTF8'), 1, NULL, 1),
  ('subs', 'bot', convert_to('{"token": "{{bot_token}}"}', 'UTF8'), 1, 5, 1),
  ('subs', 'packed', '\x0001'::BYTEA || convert_to('{{api_key}}', 'UTF8') || '\xfe'::BYTEA, 1, NULL, 1),
  ('subs', 'menu', convert_to('{"a": 1,  "a": 2}', 'UTF8'), 7, NULL, 1);
