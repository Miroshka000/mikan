-- +goose Up
-- What the mikan apps (MikanApp, Kabosu) report of their servers (#304), summed by ten
-- minutes: per inbound, per network the devices were on (the operator and the place the app
-- names, never an address) and per outcome of the check. A device counts once per bucket;
-- who it was is not kept: devreport tells devices apart by keyed hashes in memory alone.
CREATE TABLE device_reports (
  bucket        BIGINT  NOT NULL,            -- unix seconds, the start of the ten minutes
  inbound_id    BIGINT  NOT NULL REFERENCES inbounds(id) ON DELETE CASCADE,
  node_id       BIGINT  NOT NULL,            -- the inbound's, for the node's view
  -- '250-01' (MCC-MNC), 'AS8359', the operator's name in lower case; '' unknown.
  operator      TEXT    NOT NULL CHECK (length(operator) <= 32),
  operator_name TEXT    NOT NULL DEFAULT '' CHECK (length(operator_name) <= 48), -- as the app last named it
  country       TEXT    NOT NULL CHECK (country = '' OR country ~ '^[A-Z]{2}$'),   -- ISO 3166-1 alpha-2
  region        TEXT    NOT NULL CHECK (region = '' OR region ~ '^[A-Z]{2}-[A-Z0-9]{1,3}$'), -- ISO 3166-2
  outcome       TEXT    NOT NULL CHECK (outcome IN ('ok', 'timeout', 'reset', 'refused', 'tls', 'dns', 'other')),
  devices       INTEGER NOT NULL CHECK (devices > 0),
  -- Of devices: the check failed while two other inbounds of the node got through in the
  -- same report, one of them over the same transport: this inbound alone is cut off for them.
  blocked       INTEGER NOT NULL DEFAULT 0 CHECK (blocked BETWEEN 0 AND devices AND (outcome <> 'ok' OR blocked = 0)),
  ms_sum        BIGINT  NOT NULL DEFAULT 0,  -- the latency of the checks that told one, summed
  ms_count      INTEGER NOT NULL DEFAULT 0,
  last_at       BIGINT  NOT NULL,            -- the last report counted in the row
  PRIMARY KEY (bucket, inbound_id, operator, country, region, outcome)
);
-- The node's view; the rows of an inbound that goes (the cascade). The key serves the
-- window's reads and the pruning by bucket.
CREATE INDEX device_reports_node ON device_reports (node_id, bucket);
CREATE INDEX device_reports_inbound ON device_reports (inbound_id);

-- What an automatic change followed: what the detector saw (autotune.Why as JSON). '' for
-- the changes made before, and for those the detector did not make (a busy port, the stock
-- site, a target that failed its checks).
ALTER TABLE inbound_events ADD COLUMN evidence TEXT NOT NULL DEFAULT '';
-- A node's latest automatic changes, for the admin (ListNodeInboundEvents).
CREATE INDEX inbound_events_node ON inbound_events (node_id, id);

-- +goose Down
DROP INDEX inbound_events_node;
ALTER TABLE inbound_events DROP COLUMN evidence;
DROP TABLE device_reports;
