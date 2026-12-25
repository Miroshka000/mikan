-- +goose Up
-- A tariff may price its extra devices by the day (#516): its price of a device is then for 30
-- days, a device bought costs the days left of the term (7 at least), and a renewal that keeps the
-- bought devices costs them for the days it buys. Off, as until now: one price buys a place until
-- the term ends, and a renewal that keeps it costs that price once, whatever its term.
ALTER TABLE tariffs ADD COLUMN device_price_by_days BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE tariffs DROP COLUMN device_price_by_days;
