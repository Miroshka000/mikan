-- +goose Up
-- A host's fragment may now say 'off', its own "never" (#329): '' takes the panel's default
-- way of splitting the TLS ClientHello (the tls_fragment setting), which may be on.
ALTER TABLE inbound_hosts DROP CONSTRAINT inbound_hosts_fragment_check;
ALTER TABLE inbound_hosts
  ADD CONSTRAINT inbound_hosts_fragment_check CHECK (fragment IN ('', 'record', 'tcp', 'off'));

-- +goose Down
UPDATE inbound_hosts SET fragment = '' WHERE fragment = 'off';
ALTER TABLE inbound_hosts DROP CONSTRAINT inbound_hosts_fragment_check;
ALTER TABLE inbound_hosts
  ADD CONSTRAINT inbound_hosts_fragment_check CHECK (fragment IN ('', 'record', 'tcp'));
