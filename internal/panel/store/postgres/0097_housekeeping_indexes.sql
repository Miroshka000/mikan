-- +goose Up
-- The housekeeping (internal/panel/app/maintain.go) goes by time alone every ten minutes: the
-- ended pauses after an unbind and the renewal traffic of old expiries; the nodes' snapshots
-- read that traffic by expiry too. Without these each round reads the whole table.
-- bound_devices.last_seen gets none, though its idle devices go by time as well: a device's
-- every visit writes last_seen (TouchBoundDevice), and an index on it would make each visit
-- write every index of the table instead of none (no HOT update). The housekeeping chooses
-- the idle devices before its transaction instead (Devices.ForgetIdle).
-- The admin's bans have no end (NULL) and never go by time.
CREATE INDEX device_bans_until ON device_bans (until) WHERE until IS NOT NULL;
CREATE INDEX payment_access_traffic_expired ON payment_access_traffic (expired_at);

-- +goose Down
DROP INDEX payment_access_traffic_expired;
DROP INDEX device_bans_until;
