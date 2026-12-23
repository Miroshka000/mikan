package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/support"
)

const v3AlertsPath = v3InstallPath + "/alerts"

// newAlertsWorld is newOwnerWorld whose addon may send perDay alerts a day.
func newAlertsWorld(t *testing.T, perDay int64) *v3World {
	t.Helper()
	w := newOwnerWorld(t)
	w.grant(map[string]v3store.StoredPermission{"alerts:send": {Limits: map[string]int64{"alerts_per_day": perDay}}}, nil)
	return w
}

func (w *v3World) sendAlert(text string) addonAnswer {
	return w.addon(http.MethodPost, addonAlertsPath, `{"level": "warn", "text": `+strconv.Quote(text)+`}`)
}

// alertsOf is what the admin's API gives of the alerts to the caller of got.
func alertsOf(t *testing.T, got addonAnswer) (body struct {
	Out    bool             `json:"out"`
	Alerts []AddonAlertView `json:"alerts"`
}) {
	t.Helper()
	expect(t, "the alerts", got, http.StatusOK, "")
	if err := json.Unmarshal([]byte(got.body), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// The admin sees an alert until he has read it, and says whether the addon's go to his channels.
func TestAdminReadsAddonAlerts(t *testing.T) {
	w := newAlertsWorld(t, 10)
	expect(t, "an alert", w.sendAlert("Касса <b>не отвечает</b>"), http.StatusNoContent, "")
	first := alertsOf(t, w.admin(http.MethodGet, v3AlertsPath, ""))
	if len(first.Alerts) != 1 || !first.Out || first.Alerts[0].Text != "Касса <b>не отвечает</b>" || first.Alerts[0].Level != "warn" || first.Alerts[0].SeenAt != nil {
		t.Fatalf("the admin reads %+v", first)
	}
	expect(t, "one that comes meanwhile", w.sendAlert("two"), http.StatusNoContent, "")
	expect(t, "seen", w.admin(http.MethodPost, v3AlertsPath+"/seen", `{"upto": `+strconv.FormatInt(first.Alerts[0].ID, 10)+`}`), http.StatusNoContent, "")
	if got := w.admin(http.MethodGet, "/api/v1/addon-alerts/unread", ""); !strings.Contains(got.body, `"total":1`) || !strings.Contains(got.body, `{"iid":"`+v3IID+`","unread":1}`) {
		t.Errorf("unread: %d %s", got.status, got.body)
	}
	expect(t, "kept in the panel", w.admin(http.MethodPut, v3AlertsPath+"/out", `{"out": false}`), http.StatusNoContent, "")
	if got := alertsOf(t, w.admin(http.MethodGet, v3AlertsPath, "")); got.Out || len(got.Alerts) != 2 || got.Alerts[1].SeenAt == nil {
		t.Errorf("after it: %+v", got)
	}
	expect(t, "an installation nobody has", w.admin(http.MethodGet, addonInstallsPath+"/gone/alerts", ""), http.StatusNotFound, "not_found")
	expect(t, "its choice", w.admin(http.MethodPut, addonInstallsPath+"/gone/alerts/out", `{"out": false}`), http.StatusNotFound, "not_found")
}

// The day's budget bounds the alerts, and a refused one costs nothing and is not kept.
func TestAddonAlertsAreBounded(t *testing.T) {
	w := newAlertsWorld(t, 2)
	for name, body := range map[string]string{
		"1001 characters": `{"level": "info", "text": "` + strings.Repeat("я", 1001) + `"}`,
		"no text":         `{"level": "info", "text": ""}`,
		"nothing to read": `{"level": "info", "text": "\u200b \n"}`,
		"another level":   `{"level": "fatal", "text": "x"}`,
	} {
		if got := w.addon(http.MethodPost, addonAlertsPath, body); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	expect(t, "the first", w.sendAlert(strings.Repeat("я", 1000)), http.StatusNoContent, "")
	expect(t, "the second", w.sendAlert("two"), http.StatusNoContent, "")
	over := w.sendAlert("three")
	expect(t, "past the budget", over, http.StatusTooManyRequests, "budget_exhausted")
	if over.value != "alerts_per_day" {
		t.Errorf("the budget is %q", over.value)
	}
	if n := w.count(`SELECT count(*) FROM addon_alerts`); n != 2 {
		t.Errorf("%d alerts are kept", n)
	}
	w.grant(map[string]v3store.StoredPermission{}, nil)
	expect(t, "without the scope", w.sendAlert("x"), http.StatusForbidden, "scope_denied")
}

// A support operator reads the alerts, their texts only where he may see the subscribers, and decides
// nothing about them.
func TestOperatorOnlyReadsAddonAlerts(t *testing.T) {
	w := newAlertsWorld(t, 10)
	expect(t, "an alert", w.sendAlert("Иван не оплатил"), http.StatusNoContent, "")
	for _, people := range []bool{true, false} {
		operator := w.operator(support.CreateInput{Level: support.LevelChange, Extended: true, ShowPeople: people})
		got := alertsOf(t, operator(http.MethodGet, v3AlertsPath, ""))
		if len(got.Alerts) != 1 || got.Alerts[0].Hidden == people || (got.Alerts[0].Text != "") != people {
			t.Errorf("people %v: %+v", people, got.Alerts)
		}
		expect(t, "the choice", operator(http.MethodPut, v3AlertsPath+"/out", `{"out": false}`), http.StatusForbidden, "support_denied")
		expect(t, "seen", operator(http.MethodPost, v3AlertsPath+"/seen", `{"upto": 1}`), http.StatusForbidden, "support_denied")
	}
}
