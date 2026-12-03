package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/store/db"
)

// device_reports (migration 0091) is read by the detector's window and pruned by its bucket,
// the first column of its key; the node's view reads by node and bucket; the rows of an
// inbound go with it (the cascade) by an index of their own; a node's automatic changes are
// read by node. With sequential scans disabled, PostgreSQL must have a usable index even for
// the fresh empty tables.
func TestDeviceReportsUseTheirIndex(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET enable_seqscan=off"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ sql, index string }{
		{"SELECT * FROM device_reports WHERE bucket >= 1", "device_reports_pkey"},
		{"DELETE FROM device_reports WHERE bucket < 1", "device_reports_pkey"},
		{"SELECT inbound_id, operator, country, region, outcome, CAST((array_agg(operator_name ORDER BY last_at DESC))[1] AS TEXT), CAST(SUM(devices) AS BIGINT) FROM device_reports WHERE node_id = 1 AND bucket >= 1 GROUP BY inbound_id, operator, country, region, outcome ORDER BY inbound_id, operator, country, region, outcome", "device_reports_node"},
		{"DELETE FROM device_reports WHERE inbound_id = 1", "device_reports_inbound"},
		{"SELECT * FROM inbound_events WHERE node_id = 1 ORDER BY id DESC LIMIT 100", "inbound_events_node"},
	} {
		plan := explainPlan(ctx, t, conn, c.sql)
		if !strings.Contains(plan, c.index) || strings.Contains(plan, "Seq Scan on") {
			t.Errorf("%s\n  plan: %s\n  want a search by %s", c.sql, plan, c.index)
		}
	}
}

// explainPlan is the plan PostgreSQL makes for query, its lines joined.
func explainPlan(ctx context.Context, t *testing.T, conn *sql.Conn, query string) string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, "EXPLAIN "+query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "; ")
}

// reportInbound is an inbound of node for the reports to name.
func reportInbound(ctx context.Context, t *testing.T, st *Store, node int64, name, port string) db.Inbound {
	t.Helper()
	in, err := st.Q.CreateInbound(ctx, db.CreateInboundParams{NodeID: node, Name: name, Preset: "vless_reality_xhttp", Port: port, Config: "{}", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// The checks of device_reports take what devreport writes and refuse the rest: a network
// NormalizeNetwork would not make, an outcome the apps have no word for, blocked devices
// that are not there or that got through.
func TestDeviceReportsChecks(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	in := reportInbound(ctx, t, st, 1, "x", "443")
	type row struct {
		operator, name, country, region, outcome string
		devices, blocked                         int
	}
	bucket := int64(0)
	insert := func(r row) error {
		bucket += 600 // a row of its own
		_, err := st.DB.ExecContext(ctx, `INSERT INTO device_reports
			(bucket, inbound_id, node_id, operator, operator_name, country, region, outcome, devices, blocked, ms_sum, ms_count, last_at)
			VALUES ($1, $2, 1, $3, $4, $5, $6, $7, $8, $9, 0, 0, $1)`,
			bucket, in.ID, r.operator, r.name, r.country, r.region, r.outcome, r.devices, r.blocked)
		return err
	}
	for _, r := range []row{
		{"250-01", "MTS RUS", "RU", "RU-MOW", "timeout", 2, 2},
		{"AS8359", "", "RU", "RU-77", "tls", 1, 0},
		{strings.Repeat("я", 32), strings.Repeat("Я", 48), "", "", "ok", 3, 0},
		{"", "", "KZ", "KZ-ALA", "other", 1, 1},
	} {
		if err := insert(r); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
	for _, c := range []struct {
		name string
		row  row
	}{
		{"lower-case country", row{"250-01", "", "ru", "", "ok", 1, 0}},
		{"three-letter country", row{"250-01", "", "RUS", "", "ok", 1, 0}},
		{"region by name", row{"250-01", "", "RU", "Moscow", "ok", 1, 0}},
		{"long region", row{"250-01", "", "RU", "RU-ABCD", "ok", 1, 0}},
		{"lower-case region", row{"250-01", "", "RU", "ru-mow", "ok", 1, 0}},
		{"unknown outcome", row{"250-01", "", "RU", "", "blocked", 1, 0}},
		{"no devices", row{"250-01", "", "RU", "", "timeout", 0, 0}},
		{"blocked past the devices", row{"250-01", "", "RU", "", "timeout", 1, 2}},
		{"blocked below zero", row{"250-01", "", "RU", "", "timeout", 1, -1}},
		{"blocked and through", row{"250-01", "", "RU", "", "ok", 2, 1}},
		{"33-rune operator", row{strings.Repeat("я", 33), "", "RU", "", "ok", 1, 0}},
		{"49-rune name", row{"250-01", strings.Repeat("Я", 49), "RU", "", "ok", 1, 0}},
	} {
		var pg *pgconn.PgError
		if err := insert(c.row); !errors.As(err, &pg) || pg.Code != "23514" {
			t.Errorf("%s: %v, want a check violation", c.name, err)
		}
	}
}

// UpsertDeviceReports adds a report to the rows of its bucket and network: the devices, the
// blocked ones and the latencies summed, the last report's time, the operator's name kept
// when the report names none. The node is the inbound's own, and an inbound gone meanwhile
// is left out. The rows go with their inbound, and with their bucket when it is pruned.
func TestUpsertDeviceReports(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	node, err := st.Q.CreateNode(ctx, db.CreateNodeParams{Name: "n2", Address: "n2:25305", PublicHost: "203.0.113.2", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	a, b := reportInbound(ctx, t, st, 1, "a", "443"), reportInbound(ctx, t, st, 1, "b", "8443")
	c := reportInbound(ctx, t, st, node.ID, "c", "443")
	report := func(bucket, at int64, name string, ids []int64, outcomes []string, blocked []bool, ms []int64) {
		t.Helper()
		if err := st.Q.UpsertDeviceReports(ctx, db.UpsertDeviceReportsParams{
			Bucket: bucket, Operator: "250-01", OperatorName: name, Country: "RU", Region: "RU-MOW", At: at,
			InboundIds: ids, Outcomes: outcomes, Blocked: blocked, Ms: ms,
		}); err != nil {
			t.Fatal(err)
		}
	}
	report(600, 601, "MTS", []int64{a.ID, b.ID, c.ID}, []string{"ok", "timeout", "ok"}, []bool{false, true, false}, []int64{100, 0, 40})
	report(600, 650, "", []int64{a.ID, b.ID, 424242}, []string{"ok", "timeout", "ok"}, []bool{false, false, false}, []int64{50, 0, 10})
	report(600, 640, "МТС", []int64{a.ID}, []string{"ok"}, []bool{false}, []int64{0})
	report(1200, 1201, "MTS RUS", []int64{a.ID, b.ID}, []string{"ok", "reset"}, []bool{false, true}, []int64{70, 0})
	row := func(bucket, inbound, node int64, name, outcome string, devices, blocked int32, ms int64, told int32, at int64) db.DeviceReport {
		return db.DeviceReport{Bucket: bucket, InboundID: inbound, NodeID: node, Operator: "250-01", OperatorName: name,
			Country: "RU", Region: "RU-MOW", Outcome: outcome, Devices: devices, Blocked: blocked, MsSum: ms, MsCount: told, LastAt: at}
	}
	read := func() []db.DeviceReport {
		t.Helper()
		rows, err := st.Q.ListDeviceReportsSince(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(rows, func(x, y db.DeviceReport) int {
			return cmp.Or(cmp.Compare(x.Bucket, y.Bucket), cmp.Compare(x.InboundID, y.InboundID), strings.Compare(x.Outcome, y.Outcome))
		})
		return rows
	}
	want := []db.DeviceReport{
		row(600, a.ID, 1, "МТС", "ok", 3, 0, 150, 2, 650),
		row(600, b.ID, 1, "MTS", "timeout", 2, 1, 0, 0, 650),
		row(600, c.ID, node.ID, "MTS", "ok", 1, 0, 40, 1, 601),
		row(1200, a.ID, 1, "MTS RUS", "ok", 1, 0, 70, 1, 1201),
		row(1200, b.ID, 1, "MTS RUS", "reset", 1, 1, 0, 0, 1201),
	}
	if got := read(); !slices.Equal(got, want) {
		t.Fatalf("rows:\n got %+v\nwant %+v", got, want)
	}
	if since, err := st.Q.ListDeviceReportsSince(ctx, 1200); err != nil || len(since) != 2 {
		t.Fatalf("the rows since 1200: %+v, %v", since, err)
	}
	// The node's view sums the buckets, with the name reported last.
	view, err := st.Q.ListNodeDeviceReports(ctx, db.ListNodeDeviceReportsParams{NodeID: 1, Bucket: 600})
	if err != nil {
		t.Fatal(err)
	}
	wantView := []db.ListNodeDeviceReportsRow{
		{InboundID: a.ID, Operator: "250-01", Country: "RU", Region: "RU-MOW", Outcome: "ok", OperatorName: "MTS RUS", Devices: 4, MsSum: 220, MsCount: 3, LastAt: 1201},
		{InboundID: b.ID, Operator: "250-01", Country: "RU", Region: "RU-MOW", Outcome: "reset", OperatorName: "MTS RUS", Devices: 1, Blocked: 1, LastAt: 1201},
		{InboundID: b.ID, Operator: "250-01", Country: "RU", Region: "RU-MOW", Outcome: "timeout", OperatorName: "MTS", Devices: 2, Blocked: 1, LastAt: 650},
	}
	if !slices.Equal(view, wantView) {
		t.Fatalf("the node's view:\n got %+v\nwant %+v", view, wantView)
	}
	if err := st.Q.DeleteInbound(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Q.PruneDeviceReports(ctx, 1200); err != nil {
		t.Fatal(err)
	}
	if got, want := read(), want[3:4]; !slices.Equal(got, want) {
		t.Fatalf("after the inbound and the bucket went:\n got %+v\nwant %+v", got, want)
	}
}

// inbound_events.evidence is empty for an event written without it, as before migration
// 0091, and reads back as written; the node's events come the latest first.
func TestInboundEventEvidence(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	in := reportInbound(ctx, t, st, 1, "x", "443")
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO inbound_events (inbound_id, node_id, kind, network, old_value, new_value, reason, created_at)
		VALUES ($1, 1, 'port', 'tcp', '443', '2053', 'blocked', 5)`, in.ID); err != nil {
		t.Fatal(err)
	}
	const why = `{"reports":{"ok":3,"blocked":2,"networks":2,"handshake":0}}`
	if err := st.Q.AddInboundEvent(ctx, db.AddInboundEventParams{InboundID: in.ID, NodeID: 1, Kind: "port", Network: "tcp",
		OldValue: "2053", NewValue: "2083", Reason: "still_blocked", Evidence: why, CreatedAt: 9}); err != nil {
		t.Fatal(err)
	}
	events, err := st.Q.ListNodeInboundEvents(ctx, db.ListNodeInboundEventsParams{NodeID: 1, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Evidence != why || events[1].Evidence != "" || events[1].NewValue != "2053" {
		t.Fatalf("events: %+v", events)
	}
}
