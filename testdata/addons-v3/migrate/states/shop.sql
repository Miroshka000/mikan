-- A shop as 0.5.3.1 left it: the six ways of paying with their keys in the open, the official bot with its
-- rights, its KV, its place in the feed and updates it has not taken, and an invoice under way.
-- {{name}} is a credential world_test.go makes up. Schema 98.
INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1);
INSERT INTO settings (key, value) VALUES
  ('tg_enabled', 'true'), ('tg_token', '"{{bot_token}}"'), ('sub_path', '"{{sub_path}}"'), ('pay_webhook_token', '"{{pay_token}}"'),
  ('addons.bot', '"telegram"'), ('payments.provider', '"addon:yookassa"'),
  ('addon.cardlink', '{"enabled": false, "values": {"api_token": "{{cardlink_key}}", "shop_id": "shop_1", "method": "SBP"}}'),
  ('addon.cryptobot', '{"enabled": true, "values": {"token": "{{cryptobot_key}}", "testnet": false}}'),
  ('addon.platega', '{"enabled": true, "values": {"merchant_id": "5b0c6f0e-2d4a-4f7e-9c3b-8a1d2e3f4a5b", "secret": "{{platega_key}}", "method": "11"}}'),
  ('addon.rollypay', '{"enabled": false, "values": {"api_key": "{{rollypay_key}}", "signing_secret": "{{rollypay_signing}}", "test": true}}'),
  ('addon.tribute', '{"enabled": true, "values": {"api_key": "{{tribute_key}}", "products": "12, 34"}}'),
  ('addon.yookassa', '{"enabled": true, "values": {"shop_id": "500100", "secret_key": "{{yookassa_key}}", "receipt_vat_code": "7"}}');

INSERT INTO tariffs (id, name, duration_days, price_rub, on_sale, created_at) VALUES (1, 'Month', 30, 19900, 1, 1);
INSERT INTO users (id, name, sub_token, tariff_id, period_start, created_at, updated_at) VALUES
  (1, 'first', '{{sub_token}}', 1, 1, 1, 1), (2, 'second', '{{second_sub_token}}', 1, 1, 1, 1);
INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (1, 1001, 1), (2, 1002, 1);
INSERT INTO payments (provider, payload, external_id, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, pay_url, created_at, applied_at) VALUES
  ('addon:yookassa', 'paid-before', 'yk-1', 1001, 'new', 1, 1, 'Month', 19900, 'RUB', 'applied', 'https://pay.example.com/yk-1', 1, 2),
  ('addon:yookassa', 'under-way', 'yk-2', 1002, 'renew', 2, 1, 'Month', 19900, 'RUB', 'pending', 'https://pay.example.com/yk-2', 3, NULL);

INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at) VALUES
  ('telegram', '2.0.2', '["billing:invoice","bot","events","kv","users:read","users:write"]', 1, 100);
INSERT INTO addon_kv (addon_id, key, value, version, expires_at, updated_at) VALUES
  ('telegram', 'chat:1001', convert_to('{"menu": 17, "current": 1}', 'UTF8'), 4, NULL, 1),
  ('telegram', 'link:1001', convert_to('{"sent": "https://panel.example.com/{{sub_path}}/{{sub_token}}"}', 'UTF8'), 1, NULL, 1),
  ('telegram', 'once:9', '\x00ff10', 1, 5, 1);
INSERT INTO addon_events (type, user_id, tg_id, data, created_at) VALUES
  ('user.created', 1, 1001, '{}', 99), ('user.expiring', 1, 1001, '{"days": 3}', 100), ('payment.applied', 1, 1001, '{}', 101),
  ('user.expiring', 2, 1002, '{"days": 3}', 102), ('user.expired', 2, 1002, '{}', 103);
INSERT INTO addon_cursors (addon_id, last_id, updated_at) VALUES ('telegram', 3, 101);
INSERT INTO addon_updates (update_id, body, created_at) VALUES
  (70, '{"update_id": 70, "message": {"message_id": 1, "text": "/start"}}', 102), (71, '{"update_id": 71, "callback_query": {"id": "1", "data": "menu"}}', 103);
