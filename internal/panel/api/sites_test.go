package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// What the nodes counted by site is the admin's to delete, all of it at once, the switch on or
// off: the page says from which day it is kept, and an API key may do neither (#374).
func TestClearTrafficDetail(t *testing.T) {
	f := newHostFixture(t, false)
	ctx := context.Background()
	const detail, sites = "/api/v1/traffic-detail", "/api/v1/traffic-detail/sites"
	view := func() TrafficDetailView {
		t.Helper()
		status, out := f.do(http.MethodGet, detail, "")
		var v TrafficDetailView
		if status != http.StatusOK || json.Unmarshal([]byte(out), &v) != nil {
			t.Fatalf("the detail: %d %s", status, out)
		}
		return v
	}
	if v := view(); v.Since != nil {
		t.Fatalf("nothing counted, yet kept since %v", v.Since)
	}

	u, err := f.st.CreateUser(ctx, db.CreateUserParams{Name: "user", SubToken: strings.Repeat("7", 24), PeriodStart: 1, CreatedAt: 1,
		UpdatedAt: 1, ResetStrategy: "none", Tags: "[]", Source: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	now := f.deps.Now()
	first := domain.SiteDay(now.AddDate(0, 0, -2))
	for _, day := range []int64{first, domain.SiteDay(now)} {
		if err := f.st.AddUserSites(ctx, db.AddUserSitesParams{Day: day, UserIds: []int64{u.ID, u.ID}, Sites: []string{"example.com", "example.org"},
			Up: []int64{10, 20}, Down: []int64{100, 200}}); err != nil {
			t.Fatal(err)
		}
	}
	if v := view(); v.Since == nil || !v.Since.Equal(time.Unix(first, 0)) {
		t.Fatalf("kept since %v, want %v", v.Since, time.Unix(first, 0).UTC())
	}

	for _, as := range []string{"full", "read"} {
		if code, body := f.do(http.MethodDelete, sites, as); code != http.StatusForbidden || !strings.Contains(body, "session_only") {
			t.Fatalf("a %s key deleted the sites: %d %s", as, code, body)
		}
	}
	status, out := f.do(http.MethodDelete, sites, "")
	var v TrafficDetailView
	if status != http.StatusOK || json.Unmarshal([]byte(out), &v) != nil || v.Since != nil || v.Days != domain.DefaultDetailDays {
		t.Fatalf("delete: %d %s", status, out)
	}
	if rows, err := f.st.UserSites(ctx, db.UserSitesParams{UserID: u.ID, Since: 0, Lim: 10}); err != nil || len(rows) != 0 {
		t.Fatalf("left after the delete: %+v %v", rows, err)
	}
	entries, err := f.st.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 1})
	if err != nil || len(entries) != 1 || entries[0].Action != "traffic_detail.clear" || !strings.Contains(entries[0].Details.String, `"rows":4`) {
		t.Fatalf("the journal: %+v %v", entries, err)
	}
	// Nothing left, the delete still answers: the button is not a question of timing.
	if status, out := f.do(http.MethodDelete, sites, ""); status != http.StatusOK {
		t.Fatalf("delete again: %d %s", status, out)
	}
}
