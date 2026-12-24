-- The ways of paying of 0.5.0.x, before there were addons of protocol 2: two adapters, what one of them has
-- set does not read, and an invoice under way. Schema 15.
INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1);
INSERT INTO settings (key, value) VALUES
  ('tg_enabled', 'true'), ('tg_token', '"{{bot_token}}"'), ('pay_webhook_token', '"{{pay_token}}"'), ('payments.provider', '"addon:yookassa"'),
  ('addon.yookassa', '{"enabled": true, "values": {"shop_id": "500100", "secret_key": "{{yookassa_key}}"}}'),
  ('addon.cryptobot', '{"enabled": true, "values": {"token":');
INSERT INTO tariffs (id, name, duration_days, price_rub, on_sale, created_at) VALUES (1, 'Month', 30, 19900, 1, 1);
INSERT INTO users (id, name, sub_token, tariff_id, period_start, created_at, updated_at) VALUES (1, 'first', '{{sub_token}}', 1, 1, 1, 1);
INSERT INTO payments (provider, payload, external_id, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at) VALUES
  ('addon:yookassa', 'under-way', 'yk-1', 1001, 'renew', 1, 1, 'Month', 19900, 'RUB', 'pending', 3);
