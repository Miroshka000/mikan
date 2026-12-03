package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/store/db"
)

// The problem reports are pruned by time and counted by subscription and time (the limits of
// a report), each by an index of its own; a device or a subscription going finds its reports by
// one too. With sequential scans off even an empty table shows which.
func TestAppReportQueriesUseTheirIndexes(t *testing.T) {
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
		{"DELETE FROM app_reports WHERE at < 1", "app_reports_at"},
		{"SELECT count(*) FROM app_reports WHERE user_id = 1 AND at >= 1", "app_reports_user"},
		{"DELETE FROM app_reports WHERE user_id = 1", "app_reports_user"},
		{"UPDATE app_reports SET device_id = NULL WHERE device_id = 1", "app_reports_device"},
	} {
		rows, err := conn.QueryContext(ctx, "EXPLAIN "+c.sql)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		var plan []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, line)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if text := strings.Join(plan, "; "); !strings.Contains(text, c.index) {
			t.Errorf("%s\n  plan: %s\n  want a search by %s", c.sql, text, c.index)
		}
	}
}

// A report outlives the device it came from, left with none, and goes with its subscription.
// The keys a report is cleaned of are its subscription's slot's and its devices', no others.
func TestAppReportOutlivesItsDevice(t *testing.T) {
	ctx := context.Background()
	st, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []string{
		"INSERT INTO slots(id,name,uuid,secret,state,created_at) VALUES(1,'s1','u-own','own','assigned',1),(2,'s2','u-phone','phone','assigned',1),(3,'s3','u-other','other','assigned',1)",
		"INSERT INTO users(id,name,sub_token,period_start,created_at,updated_at,slot_id) VALUES(41,'u','tok41',1,1,1,1),(42,'v','tok42',1,1,1,3)",
		"INSERT INTO bound_devices(id,user_id,hwid,slot_id,created_at,last_seen,name) VALUES(7,41,'phone-0123456789',2,1,1,'Phone')",
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	keys, err := st.Q.ListUserKeys(ctx, 41)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(keys, func(a, b db.ListUserKeysRow) int { return strings.Compare(a.Uuid, b.Uuid) })
	if want := []db.ListUserKeysRow{{Uuid: "u-own", Secret: "own"}, {Uuid: "u-phone", Secret: "phone"}}; !slices.Equal(keys, want) {
		t.Errorf("the keys: %+v", keys)
	}
	id, err := st.Q.AddAppReport(ctx, db.AddAppReportParams{UserID: 41, DeviceID: sql.NullInt64{Int64: 7, Valid: true}, At: 100, App: "mikan/1.5.0", Text: "down"})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := st.Q.GetAppReport(ctx, id); err != nil || r.DeviceName != "Phone" {
		t.Fatalf("with its device: %+v %v", r, err)
	}
	if err := st.Q.DeleteBoundDevice(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if r, err := st.Q.GetAppReport(ctx, id); err != nil || r.DeviceID.Valid || r.DeviceName != "" || r.Text != "down" {
		t.Fatalf("the device gone: %+v %v", r, err)
	}
	if _, err := st.DB.ExecContext(ctx, "DELETE FROM users WHERE id = 41"); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Q.CountAppReportsSince(ctx, db.CountAppReportsSinceParams{UserID: 41, At: 0}); err != nil || n != 0 {
		t.Fatalf("the subscription gone: %d %v", n, err)
	}
}
