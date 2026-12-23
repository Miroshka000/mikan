package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/store/db"
)

// readUsers is users:read over every subscription, with the classes asked for.
func readUsers(fields ...addonauth.FieldClass) map[string]v3store.StoredPermission {
	return map[string]v3store.StoredPermission{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: fields}}
}

// writeUsers is users:write over every subscription with changes_per_day of limit.
func writeUsers(limit int64) map[string]v3store.StoredPermission {
	return map[string]v3store.StoredPermission{"users:write": {Objects: []addonauth.Selector{addonauth.SelectorAll},
		Limits: map[string]int64{"changes_per_day": limit}}}
}

// A token works only from the installation's address and in its epoch (§5.2, §12.2).
func TestAddonV3TokenBoundToAddressAndEpoch(t *testing.T) {
	w := newV3World(t)
	w.grant(readUsers(), nil)
	id := w.addUser("a")
	path := fmt.Sprintf("/api/v1/users/%d", id)
	expect(t, "own address", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
	other := call(w.via(v3Other, true), http.MethodGet, path, "", "Authorization", bearerAccess+w.token)
	expect(t, "another address", other, http.StatusUnauthorized, "unauthorized")
	expect(t, "bootstrap from another address", call(w.via(v3Other, true), http.MethodPost, sessionPath, sessionBody,
		"Authorization", v3auth.BootstrapScheme+v3Bootstrap(1)), http.StatusUnauthorized, "bootstrap_invalid")

	w.run(2) // the host starts the container anew: epoch 2
	expect(t, "token of the past epoch", w.addon(http.MethodGet, path, ""), http.StatusConflict, "epoch_stale")
	expect(t, "bootstrap of the past epoch", call(w.via(v3Peer, true), http.MethodPost, sessionPath, sessionBody,
		"Authorization", v3auth.BootstrapScheme+v3Bootstrap(1)), http.StatusConflict, "epoch_stale")
	w.token = w.session(v3Peer, v3Bootstrap(2))
	expect(t, "token of the new epoch", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
}

// A suspension holds from the next request, and the tokens it drops stay dropped when the
// grant comes back (§4.9, §5.2 p. 4). The handshake names the reason (§12.2).
func TestAddonV3SuspensionDropsTokens(t *testing.T) {
	w := newV3World(t)
	w.grant(readUsers(), nil)
	path := fmt.Sprintf("/api/v1/users/%d", w.addUser("a"))
	expect(t, "active", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
	var done v3auth.Suspension
	err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		var err error
		done, err = w.grants.Suspend(context.Background(), q, v3IID, v3auth.SuspendEmergencyStop, 0)
		return err
	})
	if err != nil || done.Tokens != 1 || !done.Changed {
		t.Fatalf("suspend: %+v, %v", done, err)
	}
	expect(t, "suspended", w.addon(http.MethodGet, path, ""), http.StatusUnauthorized, "unauthorized")
	handshake := call(w.via(v3Peer, true), http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(1))
	expect(t, "handshake while suspended", handshake, http.StatusForbidden, "grant_suspended")
	if !strings.Contains(handshake.body, `"value":"emergency_stop"`) || !strings.Contains(handshake.body, "grant (emergency_stop)") {
		t.Errorf("the handshake does not name the reason: %s", handshake.body)
	}
	if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		_, err := w.grants.Resume(context.Background(), q, v3IID, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	expect(t, "dropped token after resuming", w.addon(http.MethodGet, path, ""), http.StatusUnauthorized, "unauthorized")
}

// A grant suspended before its tokens are dropped refuses at once all the same: the grant is
// read on every request.
func TestAddonV3SuspendedGrantRefusesLiveToken(t *testing.T) {
	w := newV3World(t)
	w.grant(readUsers(), nil)
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1 WHERE iid = $1`, v3IID)
	expect(t, "live token", w.addon(http.MethodGet, fmt.Sprintf("/api/v1/users/%d", w.addUser("a")), ""), http.StatusForbidden, "grant_suspended")
}

// What each listener takes (§5.3): on the addon listener neither the admin's cookie nor a
// key; on the main one no addon token and no addon-only operation.
func TestAddonV3Listeners(t *testing.T) {
	w := newV3World(t)
	w.grant(readUsers(), nil)
	path := fmt.Sprintf("/api/v1/users/%d", w.addUser("a"))
	cookie := auth.CookieName + "=" + w.cookie
	addon, main := w.via(v3Peer, true), w.via(v3Peer, false)
	expect(t, "admin cookie on the addon listener", call(addon, http.MethodGet, path, "", "Cookie", cookie), http.StatusForbidden, "admin_credential_refused")
	expect(t, "cookie beside a live token", call(addon, http.MethodGet, path, "", "Cookie", cookie, "Authorization", bearerAccess+w.token),
		http.StatusForbidden, "admin_credential_refused")
	expect(t, "mk_ on the addon listener", call(addon, http.MethodGet, path, "", "Authorization", bearerAccess+apiKeyPrefix+strings.Repeat("k", 40)),
		http.StatusForbidden, "admin_credential_refused")
	expect(t, "mat_ on the main listener", call(main, http.MethodGet, path, "", "Authorization", bearerAccess+w.token), http.StatusUnauthorized, "wrong_listener")
	expect(t, "session on the main listener", call(main, http.MethodPost, sessionPath, sessionBody, "Cookie", cookie), http.StatusUnauthorized, "wrong_listener")
	expect(t, "the admin on the main listener", call(main, http.MethodGet, path, "", "Cookie", cookie), http.StatusOK, "")
}

// A mutation without a key is 428; a key runs it once and replays its answer; another body
// under the key is 422 (§6.7).
func TestAddonV3Idempotency(t *testing.T) {
	w := newV3World(t)
	w.grant(writeUsers(10), nil)
	id := w.addUser("a")
	path := fmt.Sprintf("/api/v1/users/%d", id)
	key := []string{idempotencyHeader, "itx:1:0"}
	expect(t, "no key", call(w.via(v3Peer, true), http.MethodPatch, path, `{"name":"b"}`, "Authorization", bearerAccess+w.token),
		http.StatusPreconditionRequired, "idempotency_required")
	first := w.addon(http.MethodPatch, path, `{"name":"b"}`, key...)
	expect(t, "first", first, http.StatusOK, "")
	w.exec(`UPDATE users SET name = 'admin-renamed' WHERE id = $1`, id)
	again := w.addon(http.MethodPatch, path, `{"name":"b"}`, key...)
	if again.status != http.StatusOK || again.body != first.body {
		t.Errorf("replay: %d %s, want the first answer %s", again.status, again.body, first.body)
	}
	if u, err := w.st.Q.GetUser(context.Background(), id); err != nil || u.Name != "admin-renamed" {
		t.Errorf("the replay ran the action again: %q, %v", u.Name, err)
	}
	expect(t, "another body", w.addon(http.MethodPatch, path, `{"name":"c"}`, key...), http.StatusUnprocessableEntity, "idempotency_mismatch")
}

// A budget is spent by the call and refuses past its limit with Retry-After to the window's
// end; two calls at once cannot both take its last unit (§4.6).
func TestAddonV3Budget(t *testing.T) {
	w := newV3World(t)
	w.grant(writeUsers(2), nil)
	path := fmt.Sprintf("/api/v1/users/%d", w.addUser("a"))
	expect(t, "1st", w.addon(http.MethodPatch, path, `{"name":"b"}`), http.StatusOK, "")
	expect(t, "2nd", w.addon(http.MethodPatch, path, `{"name":"c"}`), http.StatusOK, "")
	got := w.addon(http.MethodPatch, path, `{"name":"d"}`)
	expect(t, "3rd", got, http.StatusTooManyRequests, "budget_exhausted")
	if got.value != "changes_per_day" || got.retryAfter == "" || got.retryAfter == "0" {
		t.Errorf("exhausted: value %q, Retry-After %q", got.value, got.retryAfter)
	}

	// No window opens a budget the admin gave none of: 403, and nothing to wait for.
	w.grant(writeUsers(0), nil)
	got = w.addon(http.MethodPatch, path, `{"name":"d"}`)
	expect(t, "none given", got, http.StatusForbidden, "budget_exhausted")
	if got.value != "changes_per_day" || got.retryAfter != "" {
		t.Errorf("none given: value %q, Retry-After %q", got.value, got.retryAfter)
	}

	w.grant(writeUsers(3), nil) // one unit left, two calls race for it
	var wg sync.WaitGroup
	answers := make([]addonAnswer, 2)
	for i := range answers {
		wg.Go(func() { answers[i] = w.addon(http.MethodPatch, path, fmt.Sprintf(`{"name":"r%d"}`, i)) })
	}
	wg.Wait()
	statuses := []int{answers[0].status, answers[1].status}
	if !(statuses[0] == http.StatusOK && statuses[1] == http.StatusTooManyRequests) &&
		!(statuses[0] == http.StatusTooManyRequests && statuses[1] == http.StatusOK) {
		t.Errorf("race for the last unit: %v (%s | %s)", statuses, answers[0].body, answers[1].body)
	}
}

// A refusal is not kept under its key: nothing happened, and huma's 422 of the schema comes
// back with the whole value sent, a MiB of it here. The key stays free, so the same key with
// a valid body runs the action and keeps that answer (§6.7).
func TestAddonV3RefusalIsNotKept(t *testing.T) {
	w := newV3World(t)
	w.grant(map[string]v3store.StoredPermission{"campaigns:write": {Objects: []addonauth.Selector{addonauth.SelectorOwn}}}, nil)
	key := []string{idempotencyHeader, "evt:not-an-event:0"}
	huge := w.addon(http.MethodPost, "/api/v1/campaigns", `{"name":"`+strings.Repeat("x", 1_000_000)+`"}`, key...)
	if huge.status != http.StatusUnprocessableEntity || len(huge.body) < 1_000_000 {
		t.Fatalf("a name of a MiB: %d, %d bytes", huge.status, len(huge.body))
	}
	if n := w.count(`SELECT count(*) FROM addon_idempotency`); n != 0 {
		t.Fatalf("%d answers kept for a refusal", n)
	}
	expect(t, "the key again", w.addon(http.MethodPost, "/api/v1/campaigns", `{"name":"spring"}`, key...), http.StatusCreated, "")
	if n := w.count(`SELECT count(*) FROM addon_idempotency WHERE status = $1`, http.StatusCreated); n != 1 {
		t.Fatalf("%d answers kept for the created campaign, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM campaigns`); n != 1 {
		t.Fatalf("%d campaigns, want the one valid call's", n)
	}
}

// A key outside 1 to 255 visible ASCII characters is refused before the budget and the
// action, again on a retry: never the panel's own 500, never the action twice. The admin's
// requests do not read the header at all.
func TestAddonV3MalformedIdempotencyKey(t *testing.T) {
	w := newV3World(t)
	w.grant(writeUsers(10), nil)
	id := w.addUser("a")
	path := fmt.Sprintf("/api/v1/users/%d", id)
	malformed := map[string]string{"300 bytes": strings.Repeat("k", 300), "byte 0xFF": "itx:1:\xff", "a space": "itx 1"}
	for name, key := range malformed {
		for _, try := range []string{"first", "retry"} {
			got := w.addon(http.MethodPatch, path, `{"name":"b"}`, idempotencyHeader, key)
			expect(t, name+", "+try, got, http.StatusPreconditionRequired, "idempotency_required")
			if !strings.Contains(got.body, `"location":"header.Idempotency-Key"`) {
				t.Errorf("%s, %s: the refusal does not name the header: %s", name, try, got.body)
			}
		}
	}
	if u, err := w.st.Q.GetUser(context.Background(), id); err != nil || u.Name != "a" {
		t.Errorf("a refused key renamed the subscription: %q, %v", u.Name, err)
	}
	if used := w.count(`SELECT coalesce(sum(used), 0) FROM addon_budget_use`); used != 0 {
		t.Errorf("refused keys spent %d of the budget", used)
	}
	expect(t, "255 bytes", w.addon(http.MethodPatch, path, `{"name":"b"}`, idempotencyHeader, strings.Repeat("k", 255)), http.StatusOK, "")
	for name, key := range malformed {
		expect(t, "the admin, "+name, w.admin(http.MethodPatch, path, `{"name":"c"}`, idempotencyHeader, key), http.StatusOK, "")
	}
}

// Each scope counts its own budget (budgets.yaml): users:write spending its changes_per_day
// leaves org:write's whole, and org:write refuses past its own limit (§4.6). The admin's
// changes spend no addon's budget.
func TestAddonV3BudgetIsTheScopes(t *testing.T) {
	w := newV3World(t)
	perms := writeUsers(1000)
	perms["org:write"] = v3store.StoredPermission{Limits: map[string]int64{"changes_per_day": 1}}
	w.grant(perms, nil)
	expect(t, "users:write", w.addon(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", w.addUser("a")), `{"name":"b"}`), http.StatusOK, "")
	expect(t, "org:write", w.addon(http.MethodPost, "/api/v1/folders", `{"name":"f1"}`), http.StatusCreated, "")
	got := w.addon(http.MethodPost, "/api/v1/folders", `{"name":"f2"}`)
	expect(t, "org:write past its limit", got, http.StatusTooManyRequests, "budget_exhausted")
	if got.value != "changes_per_day" {
		t.Errorf("exhausted: value %q", got.value)
	}
	expect(t, "the admin", w.admin(http.MethodPost, "/api/v1/folders", `{"name":"f3"}`), http.StatusCreated, "")
}

// What an addon changes is the installation's in the journal, not the admin's (§6.9).
func TestAddonV3Audit(t *testing.T) {
	w := newV3World(t)
	w.grant(writeUsers(5), nil)
	expect(t, "rename", w.addon(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", w.addUser("a")), `{"name":"b"}`), http.StatusOK, "")
	line := lastAuditLine(t, w.st)
	if line.AdminID.Valid || !strings.Contains(line.Details.String, `"actor":"addon:`+v3IID+`"`) ||
		!strings.Contains(line.Details.String, `"addon_ref":"`+v3Ref+`"`) || !strings.Contains(line.Details.String, `"addon_version":"1.4.0"`) {
		t.Errorf("audit line %+v", line)
	}
}

// An answer goes out cut down to the grant: no pii without fields: [pii], no credential
// (the link) under users:read at all, whatever the handler wrote (§6.4, §9.1).
func TestAddonV3ProjectionOfTheAnswer(t *testing.T) {
	w := newV3World(t)
	id := w.addUser("ann")
	path := fmt.Sprintf("/api/v1/users/%d", id)
	w.grant(readUsers(), nil)
	got := w.addon(http.MethodGet, path, "")
	expect(t, "without pii", got, http.StatusOK, "")
	for _, cut := range []string{`"name"`, `"sub_url"`, `"note"`, `"contact"`, "ann"} {
		if strings.Contains(got.body, cut) {
			t.Errorf("without pii the answer holds %s: %s", cut, got.body)
		}
	}
	if !strings.Contains(got.body, `"state"`) {
		t.Errorf("a public field is cut: %s", got.body)
	}
	w.grant(readUsers(addonauth.ClassPII), nil)
	got = w.addon(http.MethodGet, path, "")
	if !strings.Contains(got.body, `"name":"ann"`) || strings.Contains(got.body, `"sub_url"`) {
		t.Errorf("with pii: %s", got.body)
	}
	admin := call(w.via(v3Peer, false), http.MethodGet, path, "", "Cookie", auth.CookieName+"="+w.cookie)
	if !strings.Contains(admin.body, `"sub_url"`) {
		t.Errorf("the admin's answer is cut too: %s", admin.body)
	}
}

// A list under a selector that opens only some objects is closed until handlers filter by
// ListFilter; all opens it (§4.7).
func TestAddonV3ListNeedsAll(t *testing.T) {
	w := newV3World(t)
	w.addUser("a")
	w.grant(map[string]v3store.StoredPermission{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorOwn}}}, nil)
	expect(t, "own", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusForbidden, "object_denied")
	w.grant(readUsers(), nil)
	expect(t, "all", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
}

// createUsers is users:create with users_per_day 10 and the tariffs listed; none: no list.
func createUsers(tariffs ...int64) map[string]v3store.StoredPermission {
	p := v3store.StoredPermission{Limits: map[string]int64{"users_per_day": 10}}
	if tariffs != nil {
		p.Lists = map[string][]int64{budgetTariffs: tariffs}
	}
	return map[string]v3store.StoredPermission{scopeUsersCreate: p}
}

// users:create makes subscriptions only on the tariffs the admin listed: one off the list,
// or any with the list empty, is 403 budget_exhausted and makes nothing; contact (class
// admin) is never the addon's (operations/users.yaml).
func TestAddonV3CreateUserTariffs(t *testing.T) {
	w := newV3World(t)
	tariffs, err := w.st.Q.ListTariffs(context.Background())
	if err != nil || len(tariffs) < 2 {
		t.Fatalf("seeded tariffs: %d %v", len(tariffs), err)
	}
	listed, other := tariffs[0].ID, tariffs[len(tariffs)-1].ID
	body := func(tariff int64) string { return fmt.Sprintf(`{"name":"n%d","tariff_id":%d}`, tariff, tariff) }
	before := w.count(`SELECT count(*) FROM users`)
	refused := []struct {
		name  string
		grant map[string]v3store.StoredPermission
		body  string
	}{
		{"off the list", createUsers(listed), body(other)},
		{"empty list", createUsers([]int64{}...), body(listed)},
		{"no list", createUsers(), body(listed)},
	}
	for _, c := range refused {
		w.grant(c.grant, nil)
		got := w.addon(http.MethodPost, "/api/v1/users", c.body)
		expect(t, c.name, got, http.StatusForbidden, "budget_exhausted")
		if got.value != budgetTariffs || got.retryAfter != "" {
			t.Errorf("%s: value %q, Retry-After %q", c.name, got.value, got.retryAfter)
		}
	}
	w.grant(createUsers(listed), nil)
	expect(t, "contact", w.addon(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"c","contact":"@c","tariff_id":%d}`, listed)),
		http.StatusForbidden, "scope_never")
	if n := w.count(`SELECT count(*) FROM users`); n != before {
		t.Fatalf("refused calls made %d subscriptions", n-before)
	}
	expect(t, "listed", w.addon(http.MethodPost, "/api/v1/users", body(listed)), http.StatusCreated, "")
	// The list is the addon's: the admin, a key and an operator create on any tariff.
	if err := addonTariffAllowed(context.Background(), other); err != nil {
		t.Errorf("without an addon: %v", err)
	}
}

// A refused call changed nothing and costs nothing: with users_per_day 1, a create off the
// tariff list gives its unit back, so the next one on the list still creates.
func TestAddonV3RefusalGivesTheBudgetBack(t *testing.T) {
	w := newV3World(t)
	tariffs, err := w.st.Q.ListTariffs(context.Background())
	if err != nil || len(tariffs) < 2 {
		t.Fatalf("seeded tariffs: %d %v", len(tariffs), err)
	}
	listed, other := tariffs[0].ID, tariffs[len(tariffs)-1].ID
	grant := createUsers(listed)
	p := grant[scopeUsersCreate]
	p.Limits = map[string]int64{"users_per_day": 1}
	grant[scopeUsersCreate] = p
	w.grant(grant, nil)
	expect(t, "off the list", w.addon(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"off","tariff_id":%d}`, other)),
		http.StatusForbidden, "budget_exhausted")
	expect(t, "listed", w.addon(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"on","tariff_id":%d}`, listed)),
		http.StatusCreated, "")
	expect(t, "past the day", w.addon(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"on2","tariff_id":%d}`, listed)),
		http.StatusTooManyRequests, "budget_exhausted")
	if used := w.count(`SELECT coalesce(sum(used), 0) FROM addon_budget_use WHERE scope = 'users:create'`); used != 1 {
		t.Fatalf("users_per_day used = %d, want 1", used)
	}
}

// A traffic reset gives back the whole volume used: until the panel spends bytes_per_day on
// it, the operation is closed to an addon whatever its limits, and spends nothing (§4.6).
func TestAddonV3ResetTrafficClosed(t *testing.T) {
	w := newV3World(t)
	id := w.addUser("a")
	w.exec(`UPDATE users SET used_up = 1000, used_down = 2000 WHERE id = $1`, id)
	w.grant(map[string]v3store.StoredPermission{"users:grant": {Objects: []addonauth.Selector{addonauth.SelectorAll},
		Limits: map[string]int64{"days_per_day": 30, "bytes_per_day": 1 << 40, "switches_per_day": 5}}}, nil)
	got := w.addon(http.MethodPost, fmt.Sprintf("/api/v1/users/%d/reset-traffic", id), "")
	expect(t, "reset", got, http.StatusForbidden, "scope_denied")
	if used := w.count(`SELECT used_up + used_down FROM users WHERE id = $1`, id); used != 3000 {
		t.Errorf("traffic after the refused reset: %d", used)
	}
	if n := w.count(`SELECT count(*) FROM addon_budget_use`); n != 0 {
		t.Errorf("the refused reset spent %d budget rows", n)
	}
}

// The terminal's WebSocket is no huma operation: it refuses the addon listener itself (§5.3).
func TestAddonV3TerminalRefused(t *testing.T) {
	w := newV3World(t)
	for name, hdr := range map[string][]string{
		"admin cookie": {"Cookie", auth.CookieName + "=" + w.cookie},
		"addon token":  {"Authorization", bearerAccess + w.token},
	} {
		expect(t, name, call(w.via(v3Peer, true), http.MethodGet, "/api/v1/support/terminal", "", hdr...), http.StatusForbidden, "scope_never")
	}
}
