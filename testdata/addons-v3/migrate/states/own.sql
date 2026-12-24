-- Addons that are nobody's of mikan's: of a source with a key and of one without, the admin's own image and
-- his own process, one that was taken off the host and left its data (gone), and what an adapter that was
-- removed long ago had set. Schema 98.
INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1);
INSERT INTO settings (key, value) VALUES ('tg_enabled', 'true'), ('tg_token', '"{{bot_token}}"'), ('addons.bot', '"mine"'),
  ('addon.cardlink', '{"enabled": true, "values": {"api_token": "{{cardlink_key}}", "shop_id": "shop_1"}}'), ('addon.', '{}');
INSERT INTO addon_sources (id, url, key, title, added_by, added_at) VALUES
  (1, 'github.com/Acme-Labs/shop', '{{publisher}}', 'Acme', 1, 1), (2, 'https://addons.example.com/index.json', '', 'Plain', 1, 1);
INSERT INTO addon_origins (addon_id, source_id) VALUES ('signed', 1), ('plain', 2);
INSERT INTO addon_id_claims (addon_id, source_id) VALUES ('signed', 1), ('plain', 2);
INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at) VALUES
  ('signed', '1.0.0', '["events","kv"]', 1, 50), ('plain', '0.9.0', '["kv"]', NULL, 50), ('mine', '', '["bot","kv","users:all"]', 1, 50),
  ('proc', '', '["kv"]', 1, 50), ('gone', '0.1.0', 'not a list', 1, 50);
INSERT INTO api_keys (id, admin_id, name, prefix, hash, scope, created_at, last_ip) VALUES
  (1, 1, 'mine', left('{{api_key}}', 10), encode(sha256('{{api_key}}'), 'hex'), 'full', 1, '127.0.0.1');
INSERT INTO webhook_endpoints (id, name, url, secret, events, enabled, allow_local, created_at, secret_at) VALUES
  (1, 'process', 'http://localhost:18090/hook', '{{hook_secret}}', '{}', true, true, 1, 1);
INSERT INTO addon_events (type, data, created_at) VALUES ('user.created', '{}', 60);
INSERT INTO addon_cursors (addon_id, last_id, updated_at) VALUES ('signed', 900, 1);
INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES
  ('signed', 'state', convert_to('{"n": 1}', 'UTF8'), 1, 1), ('mine', 'key', convert_to('{{api_key}}', 'UTF8'), 1, 1),
  ('proc', 'hook', convert_to('"{{hook_secret}}"', 'UTF8'), 1, 1), ('gone', 'bot', convert_to('{{bot_token}}', 'UTF8'), 1, 1);
