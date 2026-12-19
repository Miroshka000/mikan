-- +goose Up
-- Templates of clients without a tariff (custom limits and term directly, #373).
ALTER TABLE user_templates ALTER COLUMN tariff_id DROP NOT NULL;

-- +goose Down
DELETE FROM user_templates WHERE tariff_id IS NULL;
-- NULL rows are deleted immediately above and migrations run under the panel guard before serving.
-- squawk-ignore adding-not-nullable-field
ALTER TABLE user_templates ALTER COLUMN tariff_id SET NOT NULL;
