-- +goose Up
-- What mikan's own apps (MikanApp, Kabosu) send the panel and read from it (#303).
--
-- A problem report: the subscriber's words and the app's logs as the app sent them from the
-- subscription's link (POST /<token>/app/report), with the secrets taken out. They are kept
-- app_report_days days (subsrc.ReportDays) and the admin reads them on the user's card.
CREATE TABLE app_reports (
  id         BIGSERIAL PRIMARY KEY,
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  -- The bound device the report came from, by its X-Hwid; NULL: an app that sends no device
  -- id, binding off, or a device unbound since.
  device_id  BIGINT REFERENCES bound_devices(id) ON DELETE SET NULL,
  at         BIGINT NOT NULL, -- unix seconds
  app        TEXT NOT NULL,   -- X-Mikan-App as the panel read it: "mikan/1.5.0"
  agent      TEXT NOT NULL DEFAULT '',
  ip         TEXT NOT NULL DEFAULT '',
  -- The device as the app tells it (X-Device-Os, X-Ver-Os, X-Device-Model).
  os         TEXT NOT NULL DEFAULT '',
  os_version TEXT NOT NULL DEFAULT '',
  model      TEXT NOT NULL DEFAULT '',
  text       TEXT NOT NULL DEFAULT '',
  logs       TEXT NOT NULL DEFAULT '',
  logs_cut   BOOLEAN NOT NULL DEFAULT false, -- the logs were longer: their end is kept
  seen_at    BIGINT                          -- when the admin first opened it; NULL: not yet
);
CREATE INDEX app_reports_user ON app_reports (user_id, at DESC);
CREATE INDEX app_reports_at ON app_reports (at);
CREATE INDEX app_reports_device ON app_reports (device_id);

-- The version of what the subscriptions' clients connect to: one counter that every change of
-- it moves, whoever makes it (the admin, the automatic moves of ports and REALITY sites, the
-- CLI): an inbound's port, settings, node or group, an address for clients, a node's address or
-- domain, a group's own addresses, the panel's own address and the clients' TLS defaults. The
-- certificate pins of the nodes' links are in no row (files, and the certificate each node says
-- it serves): the panel moves it for them itself (sub_conn_move, subsrc's connWatch). The apps
-- poll it (GET /<token>/app/changes) and fetch the subscription again when it moved and their
-- servers changed with it. The row's lock holds the writers in line till they commit, so a reader
-- never sees a version whose change it cannot see yet; such writes are rare.
--
-- A move takes the clock's milliseconds when they are ahead of the counter, and so does the first
-- value: a restore brings back the backup's counter (pg_restore loads the row before it makes the
-- triggers), and the moves after it must never come to a number an app was handed before it, for
-- servers the restore took back.
CREATE TABLE sub_conn_version (
  id      BIGINT PRIMARY KEY CHECK (id = 1),
  version BIGINT NOT NULL
);
INSERT INTO sub_conn_version (id, version) VALUES (1, (extract(epoch FROM clock_timestamp()) * 1000)::bigint);

-- +goose StatementBegin
CREATE FUNCTION sub_conn_move() RETURNS bigint LANGUAGE sql AS $$
  UPDATE sub_conn_version SET version = GREATEST(version + 1, (extract(epoch FROM clock_timestamp()) * 1000)::bigint)
  WHERE id = 1 RETURNING version
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION sub_conn_bump() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM sub_conn_move();
  RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER inbounds_conn_rows AFTER INSERT OR DELETE ON inbounds
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump();
CREATE TRIGGER inbounds_conn AFTER UPDATE ON inbounds FOR EACH ROW
  WHEN (OLD.node_id IS DISTINCT FROM NEW.node_id OR OLD.port IS DISTINCT FROM NEW.port OR OLD.enabled IS DISTINCT FROM NEW.enabled
    OR OLD.preset IS DISTINCT FROM NEW.preset OR OLD.config IS DISTINCT FROM NEW.config OR OLD.pool_id IS DISTINCT FROM NEW.pool_id
    OR OLD.listen IS DISTINCT FROM NEW.listen)
  EXECUTE FUNCTION sub_conn_bump();
CREATE TRIGGER inbound_hosts_conn AFTER INSERT OR UPDATE OR DELETE ON inbound_hosts
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump();
CREATE TRIGGER nodes_conn_rows AFTER INSERT OR DELETE ON nodes
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump();
-- Not cert_sha256: it pins the node's API for the panel, no client sees it.
CREATE TRIGGER nodes_conn AFTER UPDATE ON nodes FOR EACH ROW
  WHEN (OLD.address IS DISTINCT FROM NEW.address OR OLD.public_host IS DISTINCT FROM NEW.public_host OR OLD.domain IS DISTINCT FROM NEW.domain
    OR OLD.enabled IS DISTINCT FROM NEW.enabled OR OLD.sni_router IS DISTINCT FROM NEW.sni_router OR OLD.sni_by_key IS DISTINCT FROM NEW.sni_by_key)
  EXECUTE FUNCTION sub_conn_bump();
CREATE TRIGGER user_group_hosts_conn AFTER INSERT OR UPDATE OR DELETE ON user_group_hosts
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump();
-- The panel's own address is its node's (subsrc.LoadConfig), and the TLS defaults are every
-- client's where an address says nothing of its own.
CREATE TRIGGER settings_conn_new AFTER INSERT ON settings FOR EACH ROW
  WHEN (NEW.key IN ('domain', 'public_host', 'client_fingerprint', 'tls_fragment'))
  EXECUTE FUNCTION sub_conn_bump();
CREATE TRIGGER settings_conn AFTER UPDATE ON settings FOR EACH ROW
  WHEN (NEW.key IN ('domain', 'public_host', 'client_fingerprint', 'tls_fragment') AND OLD.value IS DISTINCT FROM NEW.value)
  EXECUTE FUNCTION sub_conn_bump();
CREATE TRIGGER settings_conn_gone AFTER DELETE ON settings FOR EACH ROW
  WHEN (OLD.key IN ('domain', 'public_host', 'client_fingerprint', 'tls_fragment'))
  EXECUTE FUNCTION sub_conn_bump();

-- +goose Down
DROP TRIGGER settings_conn_gone ON settings;
DROP TRIGGER settings_conn ON settings;
DROP TRIGGER settings_conn_new ON settings;
DROP TRIGGER user_group_hosts_conn ON user_group_hosts;
DROP TRIGGER nodes_conn ON nodes;
DROP TRIGGER nodes_conn_rows ON nodes;
DROP TRIGGER inbound_hosts_conn ON inbound_hosts;
DROP TRIGGER inbounds_conn ON inbounds;
DROP TRIGGER inbounds_conn_rows ON inbounds;
DROP FUNCTION sub_conn_bump();
DROP FUNCTION sub_conn_move();
DROP TABLE sub_conn_version;
DROP TABLE app_reports;
