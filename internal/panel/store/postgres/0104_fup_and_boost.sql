-- +goose Up
-- Flexible Fair Usage Policy (FUP) and speed boost configuration per tariff with optional
-- per-user overrides, persistent active boost state, and 24h minute-level FUP traffic (#368).
ALTER TABLE tariffs ADD COLUMN fup JSONB CHECK (fup IS NULL OR jsonb_typeof(fup) = 'object');
ALTER TABLE tariffs ADD COLUMN boost JSONB CHECK (boost IS NULL OR jsonb_typeof(boost) = 'object');

ALTER TABLE users ADD COLUMN fup JSONB CHECK (fup IS NULL OR jsonb_typeof(fup) = 'object');
ALTER TABLE users ADD COLUMN boost JSONB CHECK (boost IS NULL OR jsonb_typeof(boost) = 'object');

-- Active speed boost per user: survives panel restarts and applies across every node.
CREATE TABLE user_boosts (
  user_id         BIGINT  PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  speed_mbps      BIGINT  NOT NULL DEFAULT 0 CHECK (speed_mbps BETWEEN 0 AND 100000),
  unlimited       BOOLEAN NOT NULL DEFAULT false,
  expires_at      BIGINT,
  volume_bytes    BIGINT  CHECK (volume_bytes IS NULL OR volume_bytes > 0),
  remaining_bytes BIGINT  CHECK (remaining_bytes IS NULL OR remaining_bytes >= 0),
  exclude_fup     BOOLEAN NOT NULL DEFAULT false,
  source          TEXT    NOT NULL CHECK (source IN ('tariff', 'manual')),
  created_at      BIGINT  NOT NULL
);

CREATE INDEX user_boosts_expires_at_idx ON user_boosts (expires_at) WHERE expires_at IS NOT NULL;

-- Minute-level FUP-eligible traffic retained for 24h so rolling FUP windows (5-1440 min,
-- main vs all scope, boost exclude_fup) survive panel restarts accurately.
CREATE TABLE fup_traffic_minute (
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  minute     BIGINT NOT NULL,
  main_bytes BIGINT NOT NULL DEFAULT 0,
  all_bytes  BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, minute)
);

CREATE INDEX fup_traffic_minute_minute_idx ON fup_traffic_minute (minute);

-- +goose Down
DROP TABLE fup_traffic_minute;
DROP TABLE user_boosts;
ALTER TABLE users DROP COLUMN boost;
ALTER TABLE users DROP COLUMN fup;
ALTER TABLE tariffs DROP COLUMN boost;
ALTER TABLE tariffs DROP COLUMN fup;
