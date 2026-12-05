-- +goose Up
-- A remote node's own site on loopback (#359): the REALITY target its own domain stands for,
-- on its own certificate. The port is picked once, when the node can first serve the site,
-- and kept: its inbounds name it in their target, so it must outlive a restart of the panel.
ALTER TABLE nodes ADD COLUMN self_steal_port INTEGER NOT NULL DEFAULT 0
  CHECK (self_steal_port BETWEEN 0 AND 65535);

-- IPv6 between the nodes: the address the admin gives the node (ipv6_host), the one the node
-- found on its interfaces and whether it reaches the internet over IPv6, as the panel last
-- heard it (ipv6_detected, ipv6_ok; a cascade is built on them before the node answers after
-- a restart of the panel), and how the node's traffic leaves for the internet.
ALTER TABLE nodes ADD COLUMN ipv6_host TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ipv6_detected TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ipv6_ok BIGINT NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN egress_ip_version TEXT NOT NULL DEFAULT ''
  CHECK (egress_ip_version IN ('', 'dual', 'ipv4', 'ipv6', 'ipv4-prefer', 'ipv6-prefer'));

-- The country of the node's server (ISO 3166-1 alpha-2) as the admin gives it; '' unknown.
ALTER TABLE nodes ADD COLUMN country TEXT NOT NULL DEFAULT ''
  CHECK (country = '' OR country ~ '^[A-Z]{2}$');

-- How a source node reaches its exit's relay, per link: '' (auto) leaves it to the panel.
ALTER TABLE relay_users ADD COLUMN ip_version TEXT NOT NULL DEFAULT ''
  CHECK (ip_version IN ('', 'auto', 'ipv4', 'ipv6', 'ipv4-prefer', 'ipv6-prefer'));

-- +goose Down
ALTER TABLE relay_users DROP COLUMN ip_version;
ALTER TABLE nodes DROP COLUMN country;
ALTER TABLE nodes DROP COLUMN egress_ip_version;
ALTER TABLE nodes DROP COLUMN ipv6_ok;
ALTER TABLE nodes DROP COLUMN ipv6_detected;
ALTER TABLE nodes DROP COLUMN ipv6_host;
ALTER TABLE nodes DROP COLUMN self_steal_port;
