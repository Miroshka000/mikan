-- +goose Up
-- The housekeeping (internal/panel/app/maintain.go) goes by time alone every ten minutes: the
-- devices nobody used for DeviceIdle, the ended pauses after an unbind and the renewal traffic
-- of old expiries; the nodes' snapshots read that traffic by expiry too. Without these each
-- round reads the whole table.
CREATE INDEX bound_devices_last_seen ON bound_devices (last_seen);
-- The admin's bans have no end (NULL) and never go by time.
CREATE INDEX device_bans_until ON device_bans (until) WHERE until IS NOT NULL;
CREATE INDEX payment_access_traffic_expired ON payment_access_traffic (expired_at);

-- +goose Down
DROP INDEX payment_access_traffic_expired;
DROP INDEX device_bans_until;
DROP INDEX bound_devices_last_seen;
