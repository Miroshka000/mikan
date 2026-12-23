package api

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/support"
)

const (
	v3ActivityPath    = v3InstallPath + "/activity"
	v3EgressLimitPath = v3InstallPath + "/egress-limit"
)

// newActivityWorld is newInstallsWorld whose addon has a host to go to: 256 MiB a day by its tier.
func newActivityWorld(t *testing.T) *v3World {
	t.Helper()
	w := newInstallsWorld(t)
	w.useManifest(installManifest("1.4.1", map[string]any{"egress": []map[string]any{{"host": "api.acme.dev"}}}))
	return w
}

func (w *v3World) activity(query string) AddonActivityView {
	w.t.Helper()
	got := w.admin(http.MethodGet, v3ActivityPath+query, "")
	expect(w.t, "the activity", got, http.StatusOK, "")
	return decoded[AddonActivityView](w.t, got)
}

// The admin reads what the addon did in the period and nothing of before it, summed by what it was.
func TestAddonActivity(t *testing.T) {
	w := newActivityWorld(t)
	hour := w.now().UTC().Truncate(time.Hour)
	at := func(back time.Duration) int64 { return hour.Add(-back).Unix() }
	const day = 24 * time.Hour
	w.exec(`INSERT INTO addon_activity (iid, hour, kind, what, detail, calls, objects) VALUES ($1, $2, 'read', 'users:read', 'all', 2, 200),
		($1, $3, 'read', 'users:read', 'all', 1, 5), ($1, $2, 'refused', 'scope_denied', 'list-nodes', 3, 0), ($1, $4, 'read', 'old:read', '', 1, 1)`, v3IID, at(0), at(2*day), at(8*day))
	w.exec(`INSERT INTO addon_bot_use (iid, hour, kind, n) VALUES ($1, $2, 'sent', 7), ($1, $3, 'refused:403', 1)`, v3IID, at(0), at(3*day))
	w.exec(`INSERT INTO addon_egress_log (iid, hour, host, port, kind, result, conns, up, down, with_secret) VALUES
		($1, $2, 'small.dev', 443, 'proxy', 'ok', 1, 1, 2, 0), ($1, $2, 'api.acme.dev', 443, 'proxy', 'ok', 4, 100, 200, 0),
		($1, $3, 'api.acme.dev', 443, 'fetch', 'ok', 1, 10, 20, 1), ($1, $2, 'api.acme.dev', 443, 'proxy', 'dns', 2, 0, 0, 0),
		($1, $2, 'evil.dev', 443, 'proxy', 'host', 9, 0, 0, 0)`, v3IID, at(0), at(2*day))
	w.exec(`INSERT INTO addon_budget_use (iid, scope, budget, window_start, used) VALUES ($1, 'users:moderate', 'actions_per_day', $2, 4),
		($1, 'users:moderate', 'actions_per_day', $3, 9), ($1, 'egress', 'egress_mib_per_day', $2, 30), ($1, 'net/fetch', 'egress_mib_per_day', $2, 12)`,
		v3IID, w.now().UTC().Truncate(day).Unix(), w.now().UTC().Truncate(day).Add(-day).Unix())

	got := w.activity("")
	if want := []AddonReadView{{Scope: "users:read", Selector: "all", Calls: 3, Objects: 205}}; !slices.Equal(got.Reads, want) {
		t.Errorf("reads %+v", got.Reads)
	}
	if want := []AddonRefusedCallView{{Code: "scope_denied", Operation: "list-nodes", Calls: 3}}; !slices.Equal(got.Refusals, want) {
		t.Errorf("refusals %+v", got.Refusals)
	}
	if want := []AddonBotUseView{{"sent", 7}, {"refused:403", 1}}; !slices.Equal(got.Messages, want) {
		t.Errorf("messages %+v", got.Messages)
	}
	var hosts []string
	for _, h := range got.Hosts {
		hosts = append(hosts, fmt.Sprintf("%s:%d %d/%d %v %d/%d %d", h.Host, h.Port, h.Conns, h.Failed, h.Failures, h.Up, h.Down, h.WithSecret))
	}
	if want := []string{"api.acme.dev:443 5/2 [dns] 110/220 1", "small.dev:443 1/0 [] 1/2 0", "evil.dev:443 0/9 [host] 0/0 0"}; !slices.Equal(hosts, want) || got.HostsAll != 3 {
		t.Errorf("hosts %q of %d", hosts, got.HostsAll)
	}
	if want := []AddonHourView{{Hour: hour.Add(-3 * day), Refused: 1}, {Hour: hour.Add(-2 * day), Objects: 5, Bytes: 30}, {Hour: hour, Objects: 200, Refused: 14, Messages: 7, Bytes: 303}}; !slices.Equal(got.Hours, want) {
		t.Errorf("hours %+v", got.Hours)
	}
	if len(got.Budgets) != 1 || got.Budgets[0].Scope != "users:moderate" || got.Budgets[0].Used != 4 || got.Budgets[0].Limit != 10 {
		t.Errorf("budgets %+v", got.Budgets)
	}
	if e := got.Egress; e.MiBPerDay != 256 || e.TierMiB != 256 || e.LoweredTo != nil || e.UsedBytes != 42 || !e.NeedsReauth {
		t.Errorf("egress %+v", e)
	}
	if got := w.activity("?days=1"); len(got.Hours) != 1 || got.Reads[0].Objects != 200 {
		t.Errorf("a day: %+v", got)
	}
	if got := w.activity("?days=30"); len(got.Reads) != 2 {
		t.Errorf("thirty days: %+v", got.Reads)
	}
	expect(t, "another period", w.admin(http.MethodGet, v3ActivityPath+"?days=365", ""), http.StatusUnprocessableEntity, "validation failed")
	expect(t, "an installation nobody has", w.admin(http.MethodGet, addonInstallsPath+"/gone/activity", ""), http.StatusNotFound, "not_found")
}

// An hour in which the addon only edited and deleted, or was refused by the bot and by the proxy, has what
// it did; the refusals are the most frequent ones, with the number of all.
func TestAddonActivityOfWhatIsNotRead(t *testing.T) {
	w := newActivityWorld(t)
	hour := w.now().UTC().Truncate(time.Hour)
	w.exec(`INSERT INTO addon_bot_use (iid, hour, kind, n) VALUES ($1, $2, 'edited', 70), ($1, $2, 'deleted', 7), ($1, $2, 'refused:429', 9)`, v3IID, hour.Unix())
	w.exec(`INSERT INTO addon_egress_log (iid, hour, host, port, kind, result, conns, up, down, with_secret) VALUES ($1, $2, 'evil.dev', 443, 'proxy', 'host', 900, 0, 0, 0)`, v3IID, hour.Unix())
	w.exec(`INSERT INTO addon_activity (iid, hour, kind, what, detail, calls, objects) SELECT $1, $2, 'refused', 'scope_denied', 'op-' || n, n, 0 FROM generate_series(1, 250) n`, v3IID, hour.Unix())
	got := w.activity("")
	if want := []AddonHourView{{Hour: hour, Refused: 250*251/2 + 909, Messages: 77}}; !slices.Equal(got.Hours, want) {
		t.Errorf("hours %+v, want %+v", got.Hours, want)
	}
	if len(got.Refusals) != activityRefusals || got.RefusalsAll != 250 || got.Refusals[0].Operation != "op-250" {
		t.Errorf("%d refusals of %d, the first %+v", len(got.Refusals), got.RefusalsAll, got.Refusals[0])
	}
}

// The changes are those of this addon alone, a page at a time, back to the start of the period.
func TestAddonActivityChanges(t *testing.T) {
	w := newActivityWorld(t)
	w.exec(`INSERT INTO audit_log (ts, action, addon_iid) SELECT $1, 'user.old', $2 FROM generate_series(1, 3)`, w.now().Add(-40*24*time.Hour).Unix(), v3IID)
	w.exec(`INSERT INTO audit_log (ts, action, addon_iid) SELECT $1, 'user.extend', $2 FROM generate_series(1, 60)`, w.now().Unix(), v3IID)
	w.exec(`INSERT INTO audit_log (ts, action, addon_iid) VALUES ($1, 'user.create', 'another'), ($1, 'user.create', NULL)`, w.now().Unix())
	first := w.activity("?days=30")
	if len(first.Changes.Items) != activityChanges || first.Changes.Next == 0 {
		t.Fatalf("%d changes, next %d", len(first.Changes.Items), first.Changes.Next)
	}
	second := w.activity("?days=30&before=" + strconv.FormatInt(first.Changes.Next, 10))
	if len(second.Changes.Items) != 10 || second.Changes.Next != 0 {
		t.Errorf("then %d changes, next %d", len(second.Changes.Items), second.Changes.Next)
	}
	for _, e := range append(first.Changes.Items, second.Changes.Items...) {
		if e.Action != "user.extend" {
			t.Errorf("a line of %s", e.Action)
		}
	}
}

// Neither the body of a change nor a secret of the addon is in the answer.
func TestAddonActivityHoldsNoSecrets(t *testing.T) {
	w := newActivityWorld(t)
	w.grant(map[string]v3store.StoredPermission{"org:write": {Limits: map[string]int64{"changes_per_day": 5}}}, nil)
	tariff := w.count(`SELECT min(id) FROM tariffs`)
	expect(t, "a change", w.addon(http.MethodPost, "/api/v1/user-templates", fmt.Sprintf(`{"name": "vip", "name_pattern": "body-of-the-call{n}", "tariff_id": %d}`, tariff)), http.StatusCreated, "")
	if n := len(w.activity("").Changes.Items); n != 1 {
		t.Fatalf("%d changes", n)
	}
	got := w.admin(http.MethodGet, v3ActivityPath, "")
	expect(t, "the activity", got, http.StatusOK, "")
	for _, secret := range []string{"body-of-the-call", w.token} {
		if strings.Contains(got.body, secret) {
			t.Errorf("%q is in %s", secret, got.body)
		}
	}
}

// The admin lowers the limit without a password, closes the way out at 0, never goes over the tier's, and
// gives back what he took with the password of a critical grant. The policy is made anew at once.
func TestSetAddonEgressLimit(t *testing.T) {
	w := newActivityWorld(t)
	set := func(body string) addonAnswer { return w.admin(http.MethodPatch, v3EgressLimitPath, body) }
	want := func(what string, got addonAnswer, mib int64, lowered bool) {
		t.Helper()
		expect(t, what, got, http.StatusOK, "")
		if v := decoded[AddonEgressLimitView](t, got); v.MiBPerDay != mib || (v.LoweredTo != nil) != lowered || v.TierMiB != 256 {
			t.Errorf("%s: %+v", what, v)
		}
	}
	w.outside.asked()
	want("lowered", set(`{"mib_per_day": 100}`), 100, true)
	if calls := w.outside.asked(); !slices.Contains(calls, "host.GrantsChanged") {
		t.Errorf("nobody makes the policy anew: %q", calls)
	}
	want("closed", set(`{"mib_per_day": 0}`), 0, true)
	for name, body := range map[string]string{"over the tier's": `{"mib_per_day": 257}`, "raised without the password": `{"mib_per_day": 50}`,
		"given back without the password": `{"mib_per_day": null}`} {
		expect(t, name, set(body), http.StatusUnprocessableEntity, "validation")
	}
	expect(t, "below 0", set(`{"mib_per_day": -1}`), http.StatusUnprocessableEntity, "validation failed")
	expect(t, "nothing said", set(`{}`), http.StatusUnprocessableEntity, "validation failed")
	if got := w.activity("").Egress; got.MiBPerDay != 0 {
		t.Fatalf("after the refusals: %+v", got)
	}
	want("raised", set(w.credentials(`, "mib_per_day": 50`)), 50, true)
	want("given back", set(w.credentials(`, "mib_per_day": null`)), 256, false)
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.egress_limit' AND admin_id IS NOT NULL`); n != 4 {
		t.Errorf("%d lines of the journal", n)
	}
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"catalog:read": {"objects": [], "fields": []}}'`)
	want("lowered of a harmless grant", set(`{"mib_per_day": 1}`), 1, true)
	want("given back to it", set(`{"mib_per_day": null}`), 256, false)
	expect(t, "an installation nobody has", w.admin(http.MethodPatch, addonInstallsPath+"/gone/egress-limit", `{"mib_per_day": 1}`), http.StatusNotFound, "not_found")
}

// What an addon did and its limit are the admin's own session's: no key, no operator of any level and no
// addon gets to them.
func TestAddonActivityIsTheOwnersAlone(t *testing.T) {
	w := newActivityWorld(t)
	refused := func(name string, by caller, code string) {
		t.Helper()
		expect(t, name+" reads", by(http.MethodGet, v3ActivityPath, ""), http.StatusForbidden, code)
		expect(t, name+" sets", by(http.MethodPatch, v3EgressLimitPath, `{"mib_per_day": 0}`), http.StatusForbidden, code)
	}
	refused("a key that reads", w.apiKey("read"), "session_only")
	refused("a full key", w.apiKey("full"), "session_only")
	refused("the addon", func(method, path, body string) addonAnswer { return w.addon(method, path, body) }, "scope_never")
	// One at a time: a new grant ends the one before it. The terminal's level is in TestAccessDecisionsSnapshot.
	for _, level := range []string{support.LevelView, support.LevelChange} {
		refused("an operator of "+level, w.operator(support.CreateInput{Level: level, Extended: level != support.LevelView, ShowPeople: true}), "support_denied")
	}
}
