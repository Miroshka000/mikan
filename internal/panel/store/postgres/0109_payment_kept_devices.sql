-- +goose Up
-- A renewal keeps the devices bought on top of its tariff when they stay with renewals, and its
-- invoice prices them: the invoice keeps how many it priced, so one that would keep more when it is
-- paid (devices bought after it) is out of date. Unset: not a renewal, or an invoice made before.
ALTER TABLE payments ADD COLUMN kept_devices BIGINT;

-- +goose Down
ALTER TABLE payments DROP COLUMN kept_devices;
