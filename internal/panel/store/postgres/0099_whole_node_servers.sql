-- +goose Up
-- A node whose every protocol a tariff or a group of clients chose one by one becomes chosen
-- whole (#402). One by one, the choice left out the protocols added to the node later, or made
-- again by its profile, and the clients never got them; the form saves such a choice as the
-- node whole since, and this brings the choices saved before to the same, once. A protocol
-- that is off counts among its node's, as in the form; a node with only some of its protocols
-- chosen keeps them one by one. The single protocols of a node chosen whole go: the node holds
-- them already. The rows of an owner that takes every server (chosen_servers 0) are read by
-- nothing and stay.
--
-- A protocol is in one row of an owner at most (the primary key): an owner with as many rows
-- of a node as the node has protocols has every one of them.
INSERT INTO tariff_nodes (tariff_id, node_id)
SELECT ti.tariff_id, i.node_id
FROM tariff_inbounds ti
JOIN tariffs t ON t.id = ti.tariff_id
JOIN inbounds i ON i.id = ti.inbound_id
WHERE t.chosen_servers = 1
GROUP BY ti.tariff_id, i.node_id
HAVING count(*) = (SELECT count(*) FROM inbounds o WHERE o.node_id = i.node_id)
ON CONFLICT DO NOTHING;

DELETE FROM tariff_inbounds ti
USING tariffs t, inbounds i, tariff_nodes tn
WHERE t.id = ti.tariff_id AND t.chosen_servers = 1
  AND i.id = ti.inbound_id
  AND tn.tariff_id = ti.tariff_id AND tn.node_id = i.node_id;

INSERT INTO user_group_nodes (group_id, node_id)
SELECT gi.group_id, i.node_id
FROM user_group_inbounds gi
JOIN user_groups g ON g.id = gi.group_id
JOIN inbounds i ON i.id = gi.inbound_id
WHERE g.chosen_servers = 1
GROUP BY gi.group_id, i.node_id
HAVING count(*) = (SELECT count(*) FROM inbounds o WHERE o.node_id = i.node_id)
ON CONFLICT DO NOTHING;

DELETE FROM user_group_inbounds gi
USING user_groups g, inbounds i, user_group_nodes gn
WHERE g.id = gi.group_id AND g.chosen_servers = 1
  AND i.id = gi.inbound_id
  AND gn.group_id = gi.group_id AND gn.node_id = i.node_id;

-- +goose Down
-- Which protocols were chosen one by one is not kept: a rollback leaves their nodes whole,
-- which the releases before read as this one does.
SELECT 1;
