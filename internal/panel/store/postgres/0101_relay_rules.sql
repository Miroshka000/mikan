-- +goose Up
-- What other nodes pass through a node's relay meets the node's own routing rules first (1):
-- those that name none of its clients and inbounds and decide by the connection
-- (domain.TransitRule). What no rule takes goes by the relay's route (outbound, exit_node_id);
-- 0 leaves it all to the route, as before (#386). A relay made from now on takes the rules when
-- no loop and no too long a chain comes of it (domain.EnsureRelay); the relays there are keep
-- the route alone, so an update moves no traffic by itself.
ALTER TABLE node_relays ADD COLUMN rules BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE node_relays DROP COLUMN rules;
