package v3store

import (
	"context"
	"testing"
)

// Each constraint of the tables of the feed refuses its bad row on its own.
func TestFeedSchemaRefusesBadRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	exec(t, st, `INSERT INTO addon_events (type, data, created_at) VALUES ('node.up', '{}', 1)`)
	exec(t, st, `INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, lease, lease_upto, leased_at, lease_expires_at, updated_at)
		VALUES ('subs', 5, 6, 9, repeat('a', 64), 8, 100, 160, 1)`)
	const event = `(SELECT max(id) FROM addon_events)`
	for _, c := range []schemaCase{
		{"a state without its subscriptions", `UPDATE addon_events SET subject_state = '{"tg_id": 5}'`, nil, "addon_events_subject_state_check"},
		{"subscriptions that are no list", `UPDATE addon_events SET subject_state = '{"subscriptions": {}}'`, nil, "addon_events_subject_state_check"},
		{"a second state of the feed", `INSERT INTO addon_feed_state (id, pruned_upto) VALUES (2, 0)`, nil, "addon_feed_state_id_check"},
		{"a feed pruned below its start", `UPDATE addon_feed_state SET pruned_upto = -1`, nil, "addon_feed_state_pruned_upto_check"},
		{"a cursor behind where its grant began", `UPDATE addon_event_cursors SET acked_id = 4`, nil, "addon_event_cursors_acked"},
		{"a floor below the feed", `UPDATE addon_event_cursors SET floor_id = -1`, nil, "addon_event_cursors_floor_id_check"},
		{"a cursor past what was given", `UPDATE addon_event_cursors SET delivered_id = 5, lease = NULL, lease_upto = NULL, leased_at = NULL, lease_expires_at = NULL`,
			nil, "addon_event_cursors_delivered"},
		{"rights of before that are no list", `UPDATE addon_event_cursors SET earlier = '{}'`, nil, "addon_event_cursors_earlier_check"},
		{"a lease without its end", `UPDATE addon_event_cursors SET lease_expires_at = NULL`, nil, "addon_event_cursors_lease"},
		{"the end of no lease", `UPDATE addon_event_cursors SET lease = NULL`, nil, "addon_event_cursors_lease"},
		{"a lease kept as it is", `UPDATE addon_event_cursors SET lease = 'l_0123456789abcdef'`, nil, "addon_event_cursors_lease_check"},
		{"a lease of what is acked", `UPDATE addon_event_cursors SET lease_upto = 6`, nil, "addon_event_cursors_lease_upto"},
		{"a lease past what was given", `UPDATE addon_event_cursors SET lease_upto = 10`, nil, "addon_event_cursors_lease_upto"},
		{"a lease that ends as it goes out", `UPDATE addon_event_cursors SET lease_expires_at = 100`, nil, "addon_event_cursors_lease_expires"},
		{"a second cursor", `INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, updated_at) VALUES ('subs', 0, 0, 0, 1)`, nil,
			"addon_event_cursors_pkey"},
		{"a cursor of no installation", `INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, updated_at) VALUES ('gone', 0, 0, 0, 1)`, nil,
			"addon_event_cursors_iid_fkey"},
		{"a delivery of no event", `INSERT INTO addon_event_deliveries (iid, event_id, scope, at) VALUES ('subs', 999, 'events.nodes:read', 1)`, nil,
			"addon_event_deliveries_event_id_fkey"},
		{"a delivery to no installation", `INSERT INTO addon_event_deliveries (iid, event_id, scope, at) VALUES ('gone', ` + event + `, 'events.nodes:read', 1)`, nil,
			"addon_event_deliveries_iid_fkey"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
}
