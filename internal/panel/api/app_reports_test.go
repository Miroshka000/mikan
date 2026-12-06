package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

// The admin's side of the problem reports: a user's list, newest first and without the logs;
// a report whole, which opening marks seen; deleting it. A key of the read scope and an operator
// who may not see the subscribers get neither the words nor the logs, and leave the report
// unseen; the operator gets no device's own name or address either.
func TestAppReportAPI(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) { d.Support = support.New(d.Store, d.Now, d.Log) })
	ctx := context.Background()
	now := f.deps.Now().Unix()
	user := func(i int) db.User {
		u, err := f.st.CreateUser(ctx, db.CreateUserParams{Name: "user" + strconv.Itoa(i), SubToken: strings.Repeat(strconv.Itoa(i), 24), PeriodStart: 1, CreatedAt: 1,
			UpdatedAt: 1, ResetStrategy: "none", Tags: "[]", Source: "admin"})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	u, other := user(1), user(2)
	var slot int64
	if err := f.deps.Store.DB.QueryRowContext(ctx, "INSERT INTO slots (name, uuid, secret, state, created_at) VALUES ('report-phone', '0f2e4c6a-1b3d-4e5f-8a9b-0c1d2e3f4a5b', 'x', 'assigned', 1) RETURNING id").
		Scan(&slot); err != nil {
		t.Fatal(err)
	}
	phone, err := f.st.CreateBoundDevice(ctx, db.CreateBoundDeviceParams{UserID: u.ID, Hwid: "phone-0123456789", SlotID: slot, CreatedAt: 1, LastSeen: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetBoundDeviceName(ctx, db.SetBoundDeviceNameParams{Name: "Ivan's phone", ID: phone.ID, UserID: u.ID}); err != nil {
		t.Fatal(err)
	}
	add := func(u db.User, at int64, text, logs string, device sql.NullInt64) int64 {
		id, err := f.st.AddAppReport(ctx, db.AddAppReportParams{UserID: u.ID, DeviceID: device, At: at, App: "mikan/1.5.0", Agent: "mihomo/1.19.32 Mikan/1.5.0",
			Ip: "203.0.113.7", Os: "Android", OsVersion: "15", Model: "Pixel 8", Text: text, Logs: logs, LogsCut: device.Valid})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	older := add(u, now-7200, "older", "a\nb\n", sql.NullInt64{})
	newer := add(u, now-60, "newer", strings.Repeat("я", 10), sql.NullInt64{Int64: phone.ID, Valid: true})
	add(other, now, "not Ivan's", "", sql.NullInt64{})
	grant, err := f.deps.Support.Create(ctx, support.CreateInput{AdminID: 1, Hours: 2, Level: support.LevelChange})
	if err != nil {
		t.Fatal(err)
	}
	// as is the admin's session (""), an API key ("full", "read") or the operator ("support").
	call := func(method, path, as string) (int, string) {
		t.Helper()
		if as != "support" {
			return f.do(method, path, as)
		}
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+grant.Token)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	reports := "/api/v1/users/" + strconv.FormatInt(u.ID, 10) + "/app-reports"
	list := func(as, query string) (int, []AppReportItem) {
		t.Helper()
		code, body := call(http.MethodGet, reports+query, as)
		var out struct {
			Days  int             `json:"days"`
			Items []AppReportItem `json:"items"`
		}
		if code == http.StatusOK && (json.Unmarshal([]byte(body), &out) != nil || out.Days != 30) {
			t.Fatalf("the list: %s", body)
		}
		return code, out.Items
	}
	open := func(id int64, as string) (int, AppReportView) {
		t.Helper()
		code, body := call(http.MethodGet, "/api/v1/app-reports/"+strconv.FormatInt(id, 10), as)
		var v AppReportView
		if code == http.StatusOK && json.Unmarshal([]byte(body), &v) != nil {
			t.Fatalf("a report: %s", body)
		}
		return code, v
	}
	seenAt := func(id int64) sql.NullInt64 {
		t.Helper()
		r, err := f.st.GetAppReport(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return r.SeenAt
	}

	code, items := list("", "")
	if code != http.StatusOK || len(items) != 2 || !items[0].At.Equal(time.Unix(now-60, 0)) {
		t.Fatalf("the list: %d %+v", code, items)
	}
	want := AppReportItem{ID: newer, At: items[0].At, App: "mikan/1.5.0", Agent: "mihomo/1.19.32 Mikan/1.5.0", IP: "203.0.113.7", DeviceID: phone.ID,
		DeviceName: "Ivan's phone", OS: "Android", OSVersion: "15", Model: "Pixel 8", Text: "newer", LogsSize: 20, LogsCut: true}
	if items[0] != want || items[1].ID != older || items[1].DeviceID != 0 || items[1].LogsSize != 4 || items[1].LogsCut || items[1].Seen {
		t.Fatalf("the list:\n%+v\nwant first\n%+v", items, want)
	}
	if code, items := list("", "?limit=1"); code != http.StatusOK || len(items) != 1 || items[0].ID != newer {
		t.Errorf("one: %d %+v", code, items)
	}
	for _, limit := range []string{"0", "101", "x"} {
		if code, _ := list("", "?limit="+limit); code != http.StatusUnprocessableEntity {
			t.Errorf("limit %s: %d", limit, code)
		}
	}
	if code, body := call(http.MethodGet, "/api/v1/users/999/app-reports", ""); code != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Errorf("an unknown user: %d %s", code, body)
	}

	// Neither the read key nor the operator reads the words, nor marks the report seen.
	for _, as := range []string{"read", "support"} {
		code, items := list(as, "")
		if code != http.StatusOK || len(items) != 2 || items[0].Text != "" || items[1].Text != "" || items[0].LogsSize != 20 {
			t.Errorf("%s: the list: %d %+v", as, code, items)
		}
		code, v := open(newer, as)
		if code != http.StatusOK || v.Text != "" || v.Logs != "" || v.LogsSize != 20 || v.Seen || seenAt(newer).Valid {
			t.Errorf("%s: the report: %d %+v", as, code, v)
		}
		// The device's name and the address are a person's: the operator gets neither.
		if hidden := as == "support"; (v.DeviceName == "") != hidden || (v.IP == "") != hidden || (items[0].DeviceName == "") != hidden {
			t.Errorf("%s: the device %q at %q", as, v.DeviceName, v.IP)
		}
	}
	code, v := open(newer, "")
	if code != http.StatusOK || v.Text != "newer" || v.Logs != strings.Repeat("я", 10) || !v.Seen || v.DeviceName != "Ivan's phone" || seenAt(newer) != (sql.NullInt64{Int64: now, Valid: true}) {
		t.Fatalf("the admin opens it: %d %+v", code, v)
	}
	if _, items := list("", ""); !items[0].Seen || items[1].Seen {
		t.Errorf("seen in the list: %+v", items)
	}
	if code, _ := open(older+newer+100, ""); code != http.StatusNotFound {
		t.Errorf("an unknown report: %d", code)
	}

	del := "/api/v1/app-reports/" + strconv.FormatInt(older, 10)
	if code, _ := call(http.MethodDelete, del, "read"); code != http.StatusForbidden {
		t.Errorf("the read key deletes: %d", code)
	}
	if code, body := call(http.MethodDelete, del, ""); code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", code, body)
	}
	if code, _ := open(older, ""); code != http.StatusNotFound {
		t.Errorf("a deleted report: %d", code)
	}
	if code, _ := call(http.MethodDelete, del, ""); code != http.StatusNotFound {
		t.Errorf("deleted again: %d", code)
	}
	rows, err := f.st.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	deleted := 0
	for _, r := range rows {
		if r.Action == "user.delete_app_report" {
			deleted++
			if r.TargetType.String != "user" || r.TargetID.String != strconv.FormatInt(u.ID, 10) || !strings.Contains(r.Details.String, `"report":`+strconv.FormatInt(older, 10)) {
				t.Errorf("the journal: %+v", r)
			}
		}
	}
	if deleted != 1 {
		t.Errorf("journal lines of the delete: %d", deleted)
	}
}

// How long the reports are kept and whether the admin is told of each: read and saved together,
// written to the journal; an API key saves nothing, nor does a value out of bounds.
func TestAppReportSettingsAPI(t *testing.T) {
	f := newHostFixture(t, false)
	get := func() AppReportSettings {
		t.Helper()
		code, body := f.do(http.MethodGet, "/api/v1/settings/app-reports", "read")
		var s AppReportSettings
		if code != http.StatusOK || json.Unmarshal([]byte(body), &s) != nil {
			t.Fatalf("settings: %d %s", code, body)
		}
		return s
	}
	if s := get(); s != (AppReportSettings{Days: 30, Notify: true}) {
		t.Errorf("the defaults: %+v", s)
	}
	if code, body := f.send(http.MethodPut, "/api/v1/settings/app-reports", `{"days":7,"notify":false}`); code != http.StatusOK || !strings.Contains(body, `"days":7`) ||
		!strings.Contains(body, `"notify":false`) {
		t.Fatalf("save: %d %s", code, body)
	}
	if s := get(); s != (AppReportSettings{Days: 7, Notify: false}) {
		t.Errorf("saved: %+v", s)
	}
	for _, body := range []string{`{"days":91,"notify":true}`, `{"days":-1,"notify":true}`} {
		if code, _ := f.send(http.MethodPut, "/api/v1/settings/app-reports", body); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", body, code)
		}
	}
	// Turning reports off deletes the kept ones: no API key does it, the full one either.
	for _, as := range []string{"read", "full"} {
		if code, body := f.do(http.MethodPut, "/api/v1/settings/app-reports", as); code != http.StatusForbidden || !strings.Contains(body, "session_only") {
			t.Errorf("the %s key saves: %d %s", as, code, body)
		}
	}
	if s := get(); s != (AppReportSettings{Days: 7, Notify: false}) {
		t.Errorf("after the refusals: %+v", s)
	}
	if n := f.audited("settings.app_reports"); n != 1 {
		t.Errorf("journal lines: %d", n)
	}
}
