-- +goose Up
-- Templates of clients without a tariff (custom limits and term directly, #373).
ALTER TABLE user_templates ALTER COLUMN tariff_id DROP NOT NULL;
ALTER TABLE user_templates ADD COLUMN device_mode TEXT;
ALTER TABLE user_templates ADD COLUMN reset_strategy TEXT;

-- +goose Down
ALTER TABLE user_templates DROP COLUMN reset_strategy;
ALTER TABLE user_templates DROP COLUMN device_mode;
DELETE FROM user_templates WHERE tariff_id IS NULL;
-- NULL rows are deleted immediately above and migrations run under the panel guard before serving.
-- squawk-ignore adding-not-nullable-field
ALTER TABLE user_templates ALTER COLUMN tariff_id SET NOT NULL;
