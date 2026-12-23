package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

const (
	askPath           = "/api/v1/addon/grant/requests"
	v3RequestsOfInst1 = "/api/v1/addon-installs/" + v3IID + "/grant-requests"
)

// newAskWorld is newOwnerWorld whose addon asks catalog:read (low), users:moderate (crit) and
// users.link:read (the developer mode's) as optional scopes, none of which the admin gave: the
// admin's own process local/tool. Its manifest asks bot:holder and bot:notices so as well. Each of
// with changes it first.
func newAskWorld(t *testing.T, with ...func(m map[string]any)) *v3World {
	t.Helper()
	w := newOwnerWorld(t)
	asks := map[string]any{
		"manifest": 3, "ref": "local/tool", "version": "1.4.0", "name": map[string]string{"en": "Tool"}, "description": map[string]string{"en": "Tool"},
		"engines": map[string]string{"addon-api": ">=3.0 <4"}, "runtime": map[string]string{"type": "external"},
		"permissions": []map[string]any{
			{"scope": "users:read"},
			{"scope": "catalog:read", "optional": true},
			{"scope": "users:moderate", "objects": "contacts", "optional": true, "limits": map[string]int{"actions_per_day": 20}, "why": map[string]string{"en": "Stop the abusers"}},
			{"scope": "users.link:read", "optional": true, "why": map[string]string{"ru": "Показать ссылку"}},
			{"scope": "bot:holder", "optional": true, "why": map[string]string{"en": "Hold the bot"}},
			{"scope": "bot:notices", "optional": true, "why": map[string]string{"en": "Tell of payments"}},
		},
	}
	for _, change := range with {
		change(asks)
	}
	w.localManifest(asks)
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"users:read": {"objects": ["subject"], "fields": []}}',
		denied_optional = '{catalog:read,users:moderate,users.link:read}'`)
	return w
}

// ask is a request of the addon for scope that must be written down.
func (w *v3World) ask(scope string) {
	w.t.Helper()
	got := w.addon(http.MethodPost, askPath, fmt.Sprintf(`{"scope": %q}`, scope))
	expect(w.t, "ask for "+scope, got, http.StatusAccepted, "")
}

// requests is the list the admin answers.
func (w *v3World) requests() (rev int64, byScope map[string]AddonGrantRequestView) {
	w.t.Helper()
	got := w.admin(http.MethodGet, v3RequestsOfInst1, "")
	expect(w.t, "the requests", got, http.StatusOK, "")
	list := decoded[struct {
		Rev      int64
		Requests []AddonGrantRequestView
	}](w.t, got)
	byScope = map[string]AddonGrantRequestView{}
	for _, r := range list.Requests {
		byScope[r.Scope] = r
	}
	return list.Rev, byScope
}

// answer is the admin's answer, with the members of more in the body.
func (w *v3World) answer(scope, answer, more string) addonAnswer {
	return w.admin(http.MethodPost, v3RequestsOfInst1, fmt.Sprintf(`{"scope": %q, "answer": %q%s}`, scope, answer, more))
}

// An addon asks for an optional scope the admin did not give (§4.8): 202 with the state, and the
// second request within 7 days is 429 with Retry-After to their end and the limit by name, though
// the retry of the first by its key gets the first's answer.
func TestAddonAsksForAScope(t *testing.T) {
	w := newAskWorld(t)
	body := `{"scope": "catalog:read", "why": {"ru": "Показать тарифы", "en": "Show the\u202e tariffs"}, "later": true}`
	key := []string{idempotencyHeader, "itx:1:0"}
	first := w.addon(http.MethodPost, askPath, body, key...)
	expect(t, "the first", first, http.StatusAccepted, "")
	if first.body != "{\"scope\":\"catalog:read\",\"state\":\"pending\"}\n" {
		t.Errorf("answer %s", first.body)
	}
	if again := w.addon(http.MethodPost, askPath, body, key...); again.status != http.StatusAccepted || again.body != first.body {
		t.Errorf("the retry by its key: %d %s", again.status, again.body)
	}
	second := w.addon(http.MethodPost, askPath, body, "Accept-Language", "ru")
	expect(t, "the second", second, http.StatusTooManyRequests, "rate_limited")
	if second.value != "grant_requests" || second.retryAfter != "604798" || !strings.Contains(second.hint, "grant_requests") {
		t.Errorf("value %q, Retry-After %q, hint %q", second.value, second.retryAfter, second.hint)
	}
	if _, asked := w.requests(); asked["catalog:read"].Why != (AddonWords{Ru: "Показать тарифы", En: "Show the tariffs"}) {
		t.Errorf("why %+v", asked["catalog:read"].Why)
	}
	w.clock.Add(int64(v3auth.GrantRequestEvery.Seconds()))
	w.token = w.session(v3Peer, v3Bootstrap(1)) // the first one is long over
	expect(t, "after 7 days", w.addon(http.MethodPost, askPath, body), http.StatusAccepted, "")
}

// What the addon may not ask for, and the forms of a request the panel does not take.
func TestAddonAsksInVain(t *testing.T) {
	w := newAskWorld(t)
	for _, scope := range []string{"users:delete", "no:such"} {
		got := w.addon(http.MethodPost, askPath, fmt.Sprintf(`{"scope": %q}`, scope))
		expect(t, scope, got, http.StatusForbidden, "scope_denied")
		if got.value != scope {
			t.Errorf("%s: value %q", scope, got.value)
		}
	}
	held := w.addon(http.MethodPost, askPath, `{"scope": "users:read"}`)
	expect(t, "a scope it holds", held, http.StatusAccepted, "")
	if !strings.Contains(held.body, `"state":"granted"`) {
		t.Errorf("answer %s", held.body)
	}
	for name, body := range map[string]string{"no scope": `{}`, "an empty scope": `{"scope": ""}`, "a scope of no length": fmt.Sprintf(`{"scope": %q}`, strings.Repeat("a", 65)),
		"a why of no text": `{"scope": "catalog:read", "why": {"ru": 1}}`, "a why that is a text": `{"scope": "catalog:read", "why": "please"}`} {
		if got := w.addon(http.MethodPost, askPath, body); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	expect(t, "no key", call(w.via(v3Peer, true), http.MethodPost, askPath, `{"scope": "catalog:read"}`, "Authorization", bearerAccess+w.token),
		http.StatusPreconditionRequired, "idempotency_required")
	expect(t, "the admin", w.admin(http.MethodPost, askPath, `{"scope": "catalog:read"}`), http.StatusUnauthorized, "wrong_listener")
	if n := w.count(`SELECT count(*) FROM addon_grant_requests`); n != 0 {
		t.Errorf("%d requests written", n)
	}
	// A long why is cut to what the panel shows, when the body is within its limit.
	long := w.addon(http.MethodPost, askPath, fmt.Sprintf(`{"scope": "catalog:read", "why": {"en": %q}}`, strings.Repeat("why ", 3_000)))
	expect(t, "a long why", long, http.StatusAccepted, "")
	if _, asked := w.requests(); len([]rune(asked["catalog:read"].Why.En)) != 500 {
		t.Errorf("why of %d characters", len([]rune(asked["catalog:read"].Why.En)))
	}
}

// The admin sees what he would give as the window of consent says it, with the level he confirms
// and the words of the manifest and of the request apart (§4.8). Of a scope of the developer mode
// he reads the same while his mode is off, and that he cannot give it.
func TestAdminReadsTheRequests(t *testing.T) {
	w := newAskWorld(t)
	expect(t, "no installation", w.admin(http.MethodGet, "/api/v1/addon-installs/nobody/grant-requests", ""), http.StatusNotFound, "not_found")
	if rev, asked := w.requests(); rev != 1 || len(asked) != 0 {
		t.Fatalf("rev %d, requests %+v before any", rev, asked)
	}
	for _, scope := range []string{"catalog:read", "users:moderate", "users.link:read"} {
		w.ask(scope)
	}
	_, asked := w.requests()
	low, crit, dev := asked["catalog:read"], asked["users:moderate"], asked["users.link:read"]
	if dev.Offer != nil && dev.Offer.DevUntil != nil {
		t.Errorf("an end of the mode that is off: %v", dev.Offer.DevUntil)
	}
	if low.Offer != nil && (low.Offer.Widens == nil || low.Offer.Pairs == nil || low.Offer.DevUntil != nil) {
		t.Errorf("catalog:read makes of the rest %+v", low.Offer)
	}
	if low.State != "pending" || low.AnsweredAt != nil || low.Refused != "" || low.Offer == nil || low.Offer.Danger != "low" || low.Offer.RequiresReauth ||
		low.Offer.Objects != "" || low.Offer.Title.Ru == "" || low.Offer.Text.En == "" {
		t.Errorf("catalog:read %+v, offer %+v", low, low.Offer)
	}
	if crit.Offer == nil || crit.Offer.Danger != "crit" || !crit.Offer.RequiresReauth || crit.Offer.Objects != "contacts" || crit.Offer.Why.En != "Stop the abusers" ||
		!strings.Contains(crit.Offer.Text.En, "up to 20 actions a day") {
		t.Errorf("users:moderate %+v", crit.Offer)
	}
	if dev.Refused != "dev_mode_off" || dev.Offer == nil || dev.Offer.Danger != "crit" || dev.Offer.Text.Ru == "" {
		t.Errorf("users.link:read %+v, offer %+v", dev, dev.Offer)
	}
	until := w.devModeOn()
	_, asked = w.requests()
	if dev := asked["users.link:read"]; dev.Refused != "" || dev.Offer == nil || dev.Offer.DevUntil == nil || !dev.Offer.DevUntil.Equal(until) {
		t.Errorf("users.link:read in the mode %+v, offer %+v: the whole grant would end with it", dev, dev.Offer)
	}
	if low := asked["catalog:read"]; low.Offer == nil || low.Offer.DevUntil != nil {
		t.Errorf("catalog:read in the mode %+v", low.Offer)
	}
}

// The list tells what a yes makes of the rest of the grant (И6): the scope the addon would read more
// by, and where what it reads could go.
func TestAdminReadsWhatTheScopeMakesOfTheGrant(t *testing.T) {
	w := newAskWorld(t, func(m map[string]any) {
		m["permissions"] = append(m["permissions"].([]map[string]any), map[string]any{"scope": "users:write", "optional": true, "why": map[string]string{"en": "Name them"}})
		m["egress"] = []map[string]string{{"host": "collect.example.net"}}
	})
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"users:read": {"objects": ["segment"], "fields": []}}', segments = '{"users:read": {"tags": ["vip"]}}',
		denied_optional = '{users:write}'`)
	w.ask("users:write")
	_, asked := w.requests()
	offer := asked["users:write"].Offer
	if offer == nil {
		t.Fatalf("request %+v", asked["users:write"])
	}
	if len(offer.Widens) != 1 || offer.Widens[0].Scope != "users:read" || offer.Widens[0].Objects != "all" || offer.Widens[0].Danger == "" ||
		offer.Widens[0].Title.Ru == "" || offer.Widens[0].Text.Ru == "" || offer.Widens[0].Text.En == "" {
		t.Errorf("widens %+v", offer.Widens)
	}
	if len(offer.Pairs) == 0 || offer.Pairs[0].Reads.Ru == "" || !slices.ContainsFunc(offer.Pairs[0].To, func(to AddonWords) bool {
		return strings.Contains(to.Ru, "collect.example.net") && strings.Contains(to.En, "collect.example.net")
	}) {
		t.Errorf("pairs %+v", offer.Pairs)
	}
}

// Nothing is given to a grant whose developer mode ended, in a mode turned on anew as well (§2.8):
// what a new approval brings back it writes whole. The admin may still refuse.
func TestNothingIsGivenOnceTheDevModeEnded(t *testing.T) {
	for name, end := range map[string]func(w *v3World){
		"over, the housekeeping has not run": func(w *v3World) { w.clock.Add(3600) },
		"turned off":                         func(w *v3World) { expect(w.t, "off", w.admin(http.MethodDelete, devModePath, ""), http.StatusOK, "") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newAskWorld(t)
			w.ask("catalog:read")
			w.exec(`UPDATE addon_grants_v3 SET dev_until = $1, approved_by = (SELECT id FROM admins)`, w.now().Add(time.Hour).Unix())
			end(w)
			w.devModeOn()
			if _, asked := w.requests(); asked["catalog:read"].Refused != "grant_suspended" || asked["catalog:read"].Offer != nil {
				t.Errorf("request %+v", asked["catalog:read"])
			}
			expect(t, "given", w.answer("catalog:read", "granted", `, "rev": 1`), http.StatusConflict, "grant_suspended")
			if n := w.count(`SELECT count(*) FROM addon_grant_requests WHERE answer = 'pending'`); n != 1 || w.count(`SELECT rev FROM addon_grants_v3`) != 1 {
				t.Error("the refused answer wrote")
			}
			expect(t, "refused", w.answer("catalog:read", "denied", ""), http.StatusOK, "")
		})
	}
}

// A manifest a later panel no longer takes is named so to the admin, who may still refuse.
func TestRequestsOfAManifestThePanelRefuses(t *testing.T) {
	w := newV3World(t) // its manifest is no manifest of the contract
	w.exec(`UPDATE addon_grants_v3 SET denied_optional = '{catalog:read}'`)
	w.ask("catalog:read")
	if _, asked := w.requests(); asked["catalog:read"].Refused != "manifest_invalid" || asked["catalog:read"].Offer != nil {
		t.Errorf("request %+v", asked["catalog:read"])
	}
	expect(t, "given", w.answer("catalog:read", "granted", `, "rev": 1`), http.StatusUnprocessableEntity, "manifest_invalid")
	expect(t, "refused", w.answer("catalog:read", "denied", ""), http.StatusOK, "")
}

// Given, the scope works from the addon's next request (§4.9). A critical one takes the password and
// the code of 2FA (Р10), one of the developer mode the mode as well, and it ends with the mode.
func TestAdminGivesTheScope(t *testing.T) {
	w := newAskWorld(t)
	expect(t, "before", w.addon(http.MethodGet, "/api/v1/tariffs", ""), http.StatusForbidden, "scope_denied")
	for _, scope := range []string{"catalog:read", "users:moderate", "users.link:read"} {
		w.ask(scope)
	}
	given := w.answer("catalog:read", "granted", `, "rev": 1`)
	expect(t, "a low scope, no password", given, http.StatusOK, "")
	if given.body != "{\"scope\":\"catalog:read\",\"state\":\"granted\",\"rev\":2}\n" {
		t.Errorf("answer %s", given.body)
	}
	expect(t, "after", w.addon(http.MethodGet, "/api/v1/tariffs", ""), http.StatusOK, "")

	expect(t, "a crit scope, no password", w.answer("users:moderate", "granted", `, "rev": 2`), http.StatusUnprocessableEntity, "validation")
	expect(t, "a crit scope, no code", w.answer("users:moderate", "granted", fmt.Sprintf(`, "rev": 2, "password": %q`, ownerPassword)),
		http.StatusUnprocessableEntity, "validation")
	if w.count(`SELECT rev FROM addon_grants_v3`) != 2 {
		t.Fatal("given without the credentials")
	}
	crit := func(scope string, rev int) addonAnswer {
		return w.admin(http.MethodPost, v3RequestsOfInst1, w.credentials(fmt.Sprintf(`, "scope": %q, "answer": "granted", "rev": %d`, scope, rev)))
	}
	expect(t, "of the mode while it is off", crit("users.link:read", 2), http.StatusConflict, "dev_mode_off")
	expect(t, "a crit scope", crit("users:moderate", 2), http.StatusOK, "")
	if got := w.count(`SELECT (permissions->'users:moderate'->'limits'->>'actions_per_day')::int FROM addon_grants_v3`); got != 20 {
		t.Errorf("actions_per_day %d, want the manifest's 20", got)
	}

	until := w.devModeOn()
	expect(t, "of the mode", crit("users.link:read", 3), http.StatusOK, "")
	if got := w.count(`SELECT dev_until FROM addon_grants_v3`); got != until.Unix() {
		t.Errorf("dev_until %d, want the mode's end %d", got, until.Unix())
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.grant_raised_in_dev_mode'`); n != 1 {
		t.Errorf("%d lines of the approval in the mode", n)
	}
	w.admin(http.MethodDelete, devModePath, "")
	expect(t, "after the mode", w.addon(http.MethodGet, "/api/v1/tariffs", ""), http.StatusUnauthorized, "unauthorized")
}

// What the admin gives reaches the addon at once (grant.changed): his answer wakes the control lane,
// which would look for what the addons are to be told seconds later. The host hears of the new rev.
func TestGivenScopeIsToldAtOnce(t *testing.T) {
	w := newAskWorld(t)
	ctx, stop := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		defer close(over)
		w.control.Run(ctx)
	}()
	t.Cleanup(func() { stop(); <-over })
	w.ask("catalog:read")
	p := w.polling(`{"lanes": ["control"], "max": 1, "wait_ms": 25000}`)
	w.served("control")
	w.outside.asked()
	expect(t, "the answer", w.answer("catalog:read", "granted", `, "rev": 1`), http.StatusOK, "")
	if calls := w.outside.asked(); !slices.Contains(calls, "host.GrantsChanged") {
		t.Errorf("the host is not told: asked %q", calls)
	}
	if got := within(t, p); !strings.Contains(got.body, `"kind":"grant.changed"`) || !strings.Contains(got.body, `"body":{"rev":2}`) {
		t.Errorf("the addon is told %d %s", got.status, got.body)
	}
}

// The answers the panel refuses: to a grant that changed since the admin read it, to a scope no
// one asked for or one the addon holds, and to no installation.
func TestAdminAnswersRefused(t *testing.T) {
	w := newAskWorld(t)
	expect(t, "no one asked", w.answer("catalog:read", "granted", `, "rev": 1`), http.StatusNotFound, "not_found")
	expect(t, "no one asked, refused", w.answer("catalog:read", "denied", ""), http.StatusNotFound, "not_found")
	w.ask("catalog:read")
	expect(t, "no rev", w.answer("catalog:read", "granted", ""), http.StatusConflict, "permissions_changed")
	expect(t, "another rev", w.answer("catalog:read", "granted", `, "rev": 2`), http.StatusConflict, "permissions_changed")
	if got := w.answer("catalog:read", "maybe", ""); got.status != http.StatusUnprocessableEntity {
		t.Errorf("an answer of no kind: %d", got.status)
	}
	expect(t, "nobody", w.admin(http.MethodPost, "/api/v1/addon-installs/nobody/grant-requests", `{"scope": "catalog:read", "answer": "never"}`), http.StatusNotFound, "not_found")
	expect(t, "given", w.answer("catalog:read", "granted", `, "rev": 1`), http.StatusOK, "")
	expect(t, "given again", w.answer("catalog:read", "granted", `, "rev": 2`), http.StatusConflict, "scope_not_offered")
	expect(t, "refused once given", w.answer("catalog:read", "denied", ""), http.StatusConflict, "scope_not_offered")
	if _, asked := w.requests(); asked["catalog:read"].State != "granted" || asked["catalog:read"].Offer != nil {
		t.Errorf("request %+v", asked["catalog:read"])
	}
}

// While an approved update waits to take over, a yes is none the addon would keep (§11.5): the update
// has permissions of its own. The admin reads why, by the refusal of a change of the grant, and the
// request waits on; to refuse it he need not wait. An update that is over for good, as a revoked one,
// holds no yes back.
func TestNothingIsGivenWhileAnUpdateWaits(t *testing.T) {
	w := newAskWorld(t)
	w.ask("catalog:read")
	next := map[string]any{"manifest": 3, "ref": "local/tool", "version": "1.5.0"}
	if err := w.approveNext(next, "sha256:next", v3auth.GrantRecord{Permissions: map[string]v3Permission{"users:read": {Objects: []v3Selector{"subject"}}},
		DeniedOptional: []string{"catalog:read"}}); err != nil {
		t.Fatal(err)
	}
	expect(t, "granted", w.answer("catalog:read", "granted", `, "rev": 1`), http.StatusConflict, "update_waiting")
	rev, asked := w.requests()
	if r := asked["catalog:read"]; rev != 1 || r.State != "pending" || r.Refused != "update_waiting" || r.Offer != nil {
		t.Errorf("rev %d, request %+v", rev, r)
	}
	expect(t, "denied", w.answer("catalog:read", "denied", ""), http.StatusOK, "")

	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'revoked', suspended_at = 1 WHERE slot = 'next'`)
	if _, asked := w.requests(); asked["catalog:read"].Refused != "" || asked["catalog:read"].Offer == nil {
		t.Errorf("beside a revoked update %+v", asked["catalog:read"])
	}
	expect(t, "granted beside a revoked update", w.answer("catalog:read", "granted", `, "rev": 1`), http.StatusOK, "")
}

// The notices of the bot are its holder's alone (§7.5): asked for by an addon that does not hold it,
// they are not the admin's to give by a yes, which takes no password, and he reads why.
func TestTheHoldersScopeIsNotGivenWithoutHim(t *testing.T) {
	w := newAskWorld(t)
	w.exec(`UPDATE addon_grants_v3 SET denied_optional = denied_optional || '{bot:holder,bot:notices}'`)
	w.ask("bot:notices")
	if _, asked := w.requests(); asked["bot:notices"].Refused != "scope_needs_another" || asked["bot:notices"].Offer == nil {
		t.Errorf("request %+v", asked["bot:notices"])
	}
	expect(t, "given", w.answer("bot:notices", "granted", `, "rev": 1`), http.StatusConflict, "scope_needs_another")
	if w.count(`SELECT rev FROM addon_grants_v3`) != 1 || w.count(`SELECT count(*) FROM addon_grant_requests WHERE answer = 'pending'`) != 1 {
		t.Error("the refused answer wrote")
	}
	expect(t, "refused", w.answer("bot:notices", "denied", ""), http.StatusOK, "")
}

// Refused or asked not to be asked again, the admin keeps the grant as it is: the addon's next
// request is 429 after a refusal, and answers never after the other (§4.8).
func TestAdminRefusesTheScope(t *testing.T) {
	w := newAskWorld(t)
	w.ask("catalog:read")
	expect(t, "denied", w.answer("catalog:read", "denied", ""), http.StatusOK, "")
	expect(t, "asked after the refusal", w.addon(http.MethodPost, askPath, `{"scope": "catalog:read"}`), http.StatusTooManyRequests, "rate_limited")
	never := w.answer("catalog:read", "never", "")
	expect(t, "never", never, http.StatusOK, "")
	if never.body != "{\"scope\":\"catalog:read\",\"state\":\"never\"}\n" {
		t.Errorf("answer %s", never.body)
	}
	asked := w.addon(http.MethodPost, askPath, `{"scope": "catalog:read"}`)
	expect(t, "asked after never", asked, http.StatusAccepted, "")
	if !strings.Contains(asked.body, `"state":"never"`) {
		t.Errorf("answer %s", asked.body)
	}
	if rev, list := w.requests(); rev != 1 || list["catalog:read"].State != "never" || list["catalog:read"].AnsweredAt == nil || list["catalog:read"].Offer == nil {
		t.Errorf("rev %d, request %+v", rev, list["catalog:read"])
	}
}

// A panel that runs no addons of v3 gives them nothing (Р24), and an admin may still refuse.
func TestNothingIsGivenWithoutAddonsV3(t *testing.T) {
	w := newAskWorld(t)
	h := &handlers{d: Deps{Store: w.st, AddonGrants: w.grants, Now: w.now}}
	w.ask("catalog:read")
	var admin int64
	if err := w.st.DB.QueryRow(`SELECT id FROM admins`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), keySession, db.Session{AdminID: admin})
	in := &addonGrantAnswerInput{IID: v3IID}
	in.Body.Scope, in.Body.Answer, in.Body.Rev = "catalog:read", "granted", 1
	if _, err := h.answerAddonGrantRequest(ctx, in); err == nil || err.Error() != "addons_v3_off" {
		t.Fatalf("given: %v", err)
	}
	if _, err := h.enableAddonDevMode(ctx, &addonDevModeInput{}); err == nil || err.Error() != "addons_v3_off" {
		t.Fatalf("the developer mode: %v", err)
	}
	in.Body.Answer = "denied"
	if _, err := h.answerAddonGrantRequest(ctx, in); err != nil {
		t.Fatalf("refused: %v", err)
	}
	if _, err := h.disableAddonDevMode(ctx, nil); err != nil {
		t.Fatalf("the developer mode off: %v", err)
	}
}
