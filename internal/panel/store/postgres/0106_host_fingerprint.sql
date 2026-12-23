-- +goose Up
-- A client address (inbound_hosts) has no TLS fingerprint of its own any more. The panel sets
-- one in three places: its own (client_fingerprint), a protocol's (its template's
-- mikan.client.fingerprint) and a node's routing outbound. Every address of a protocol, the
-- extra ones too, sends the protocol's, else the panel's.
--
-- The default address's column repeated its template's, which keeps it. The other addresses'
-- own ones are written to the journal first, one line each, so the admin sees what an address
-- sent before; the down step puts them back from there.
INSERT INTO audit_log (ts, action, target_type, target_id, details)
SELECT EXTRACT(EPOCH FROM now())::BIGINT, 'inbound.host_fingerprint_dropped', 'inbound', i.name,
  json_build_object('host_id', h.id, 'inbound_id', h.inbound_id, 'address', h.address, 'port', h.port, 'fingerprint', h.fingerprint)::text
FROM inbound_hosts h JOIN inbounds i ON i.id = h.inbound_id
WHERE h.position > 0 AND h.fingerprint <> ''
ORDER BY h.inbound_id, h.position;

ALTER TABLE inbound_hosts DROP COLUMN fingerprint;

-- +goose Down
-- The extra addresses get back the latest of what the up step logged. The default ones stay
-- empty until their template's next write: subscriptions read the template for them, not
-- this column.
ALTER TABLE inbound_hosts ADD COLUMN fingerprint TEXT NOT NULL DEFAULT '';

UPDATE inbound_hosts h SET fingerprint = d.fingerprint
FROM (
  SELECT DISTINCT ON (host_id) host_id, fingerprint FROM (
    SELECT id, (details::json->>'host_id')::BIGINT AS host_id, details::json->>'fingerprint' AS fingerprint
    FROM audit_log WHERE action = 'inbound.host_fingerprint_dropped'
  ) logged
  ORDER BY host_id, id DESC
) d
WHERE h.id = d.host_id AND h.position > 0;
