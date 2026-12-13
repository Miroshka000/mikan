-- +goose Up
-- Separate concurrent IP limit alongside bound HWID devices (#368).
ALTER TABLE tariffs ADD COLUMN ip_limit BIGINT CHECK (ip_limit > 0);
ALTER TABLE users ADD COLUMN ip_limit BIGINT CHECK (ip_limit > 0);
ALTER TABLE user_templates ADD COLUMN ip_limit BIGINT CHECK (ip_limit BETWEEN 0 AND 1000);

-- Preserve existing behaviour for bound tariffs, users and templates that had a device
-- limit: until now device_limit also capped concurrent IPs on the nodes. Going forward,
-- ip_limit IS NULL unambiguously means no concurrent IP cap (or inherit on user_templates).
UPDATE tariffs SET ip_limit = device_limit WHERE device_mode = 'bound' AND device_limit IS NOT NULL;
UPDATE users SET ip_limit = device_limit WHERE device_mode = 'bound' AND device_limit IS NOT NULL;
UPDATE user_templates ut
SET ip_limit = ut.device_limit
FROM tariffs t
WHERE ut.tariff_id = t.id AND t.device_mode = 'bound' AND ut.device_limit IS NOT NULL;

-- +goose Down
ALTER TABLE user_templates DROP COLUMN ip_limit;
ALTER TABLE users DROP COLUMN ip_limit;
ALTER TABLE tariffs DROP COLUMN ip_limit;
