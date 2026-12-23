package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// The contract tests of §13.6: what every panel of addons v3 answers an addon, whatever its SDK. Each
// point of the section is a subtest and each rule of it one below, so that -v tells what holds what. A
// rule runs here against the panel whose admin installed the addon by the window of consent
// (newContractWorld); one that a test of its own part holds in full names that test in heldBy instead of
// repeating it.

// contractRule is a rule of a point of §13.6.
type contractRule struct {
	name string
	// run checks the rule on a panel of its own; nil for one the tests of heldBy hold alone.
	run func(t *testing.T, w *v3World)
	// heldBy are the tests that hold it or more of it: the package under internal/panel and the name.
	heldBy []string
}

type contractPoint struct {
	name  string
	rules []contractRule
}

var contractPoints = []contractPoint{
	{"1 token of another, out of time, another address, a past epoch", []contractRule{
		{"another address and a token nobody was given are 401", contractForeignToken, []string{"api.TestAddonV3TokenBoundToAddressAndEpoch", "addons/v3auth.TestAuthenticateRefusals", "addons/v3auth.TestExchangeRefusals"}},
		{"a token out of time is 401 token_expired and the handshake gives the next", contractExpiredToken, []string{"addons/v3auth.TestAuthenticateRefusals"}},
		{"a token and a bootstrap of a past epoch are 409 epoch_stale", contractPastEpoch, []string{"api.TestAddonV3TokenBoundToAddressAndEpoch"}},
		{"the token of the build before an update is 409 epoch_stale once the update took over", contractUpdatedBuild, []string{"addons/v3auth/v3store.TestUpdateTakesOverAtItsHandshake"}},
		{"a build of no slot is 403 grant_digest", contractForeignBuild, []string{"addons/v3auth.TestExchangeRefusals"}},
		{"suspended: the token is 401, the handshake 403 grant_suspended with the reason", contractSuspended, []string{"api.TestSuspendedAddonIsOutAtOnce", "addons/v3auth.TestSuspensionNamesItsReason"}},
	}},
	{"2 scope outside the grant, object outside the selector, never, another tier", []contractRule{
		{"a scope outside the grant is 403 scope_denied", contractScopeOutside, []string{"api.TestAddonScopeOutsideGrantSkipsObject"}},
		{"an object outside the selector is 404 object_denied, as one that is not there, and in no list", contractObjectOutside, []string{"api.TestAddonV3ObjectMatrix", "addons/v3auth.TestOperationSelectorObjectMatrix", "api.TestAddonListIsWhatMatchOpens"}},
		{"a segment without a condition is not given and matches nobody", contractEmptySegment, []string{"addons/v3auth.TestSegmentEmpty", "addons/v3auth.TestMatchSegment", "addons/v3auth/v3store.TestSchemaStoresOnlyTheSegmentsGoReadsAsNarrowing"}},
		{"an operation of the admin's is 403 scope_never", contractNever, []string{"api.TestAddonV3TerminalRefused"}},
		{"a scope of another tier is 403 tier_denied at the window and the install", contractTier, []string{"addons/spec.TestCheckManifestByTier"}},
	}},
	{"3 budget used up, a repeated Idempotency-Key, one with another body", []contractRule{
		{"the grant has the defaults of the budgets, and the lists and ranges the admin chose alone", contractChosenGrant, []string{"addons/v3consent.TestApplyGivesTheWholeGrant", "addons/v3consent.TestScopeWithoutItsListDoesNothing"}},
		{"past the budget the admin set a call is 429 budget_exhausted with Retry-After", contractBudget, []string{"api.TestAddonV3Budget", "api.TestAddonIdempotencyAndBudget"}},
		{"a repeated key gives the first answer, with another body 422 idempotency_mismatch", contractIdempotency, []string{"api.TestAddonV3Idempotency"}},
		{"a budget used up is told to the admin once a window", nil, []string{"app.TestAddonBudgetIsToldOfOnce"}},
	}},
	{"4 an event delivered again does no harm, a gap is told", []contractRule{
		{"a batch without an ack comes again with the same ids", contractRedelivery, []string{"addons/v3auth/v3store.TestFeedGivesABatchUntilItIsAcked"}},
		{"an action by an event is done once, and its key opens that event's objects alone", contractActionByEvent, []string{"addons/v3auth/v3store.TestDeliveredEvent", "addons/v3auth.TestMatchEvent"}},
		{"events pruned before the addon read them are a gap", contractGap, []string{"addons/v3auth/v3store.TestFeedTellsOfTheGap"}},
		{"10,000 events of others do not hold up its own", nil, []string{"addons/v3auth/v3store.TestOthersEventsDoNotHoldAnAddonsOwn", "addons/inbox.TestPollGoesOnThroughTheFeed"}},
	}},
	{"5 new fields and values of enumerations break nothing", []contractRule{
		{"session, poll, answer, ack and status pass over what they do not know, an unknown lane too", contractUnknownFields, []string{"api.TestAddonSessionTellsAllOfTheGrant", "api.TestAddonTakesAnItemAndAnswersIt", "api.TestAddonPollOfNoLaneWaitsItsWait", "addons/inbox.TestAnswerSkipsUnknownFields"}},
	}},
	{"6 the deadline of a hook, 429 and 503 with Retry-After", []contractRule{
		{"an item the addon took and did not answer is 504 addon_timeout to its caller", contractDeadline, []string{"api.TestPageCallWithoutAnAnswer"}},
		{"the ninth waiting poll is 429 pending_polls", nil, []string{"api.TestAddonHoldsEightPolls"}},
		{"the sixth change of a second is 429 mutations", nil, []string{"api.TestAddonProtocolCallsAreNoMutations"}},
		{"an upload beside another is 429", nil, []string{"api.TestAddonUIBundleOneUploadAtATime"}},
		{"a call of an addon that does not poll is 503 addon_unavailable", contractUnavailable, []string{"api.TestPageCallWithoutAnAnswer"}},
		{"an index out of date is 503 catalog_stale", contractStaleIndex, []string{"api.TestAddonCatalog"}},
	}},
	{"7 an older minor of the panel by features", []contractRule{
		{"an addon of a later minor or of an unknown capability is 409 panel_outdated", contractLaterAddon, []string{"addons/spec.TestCheckManifestPanelFeatures", "addons/spec.TestCheckManifestOrder"}},
		{"what is optional of a later minor and what waits for its phase is inactive, the rest works", contractInactive, []string{"addons/spec.TestCheckManifestLeavesInactiveOut"}},
		{"the handshake gives the capabilities both sides have, none included", contractFeatures, []string{"api.TestAddonSessionOfAnEmptyGrant"}},
	}},
	{"8 without the optional permissions the addon does well", []contractRule{
		{"a denied scope is told in the handshake, its call is 403 scope_denied, and the health stays", contractDeniedOptional, []string{"addons/v3consent.TestDeniedScopeGoesWithAllOfIt", "addons/inbox.TestHealthOfTheLanes"}},
	}},
}

func TestAddonV3Contract(t *testing.T) {
	for _, point := range contractPoints {
		t.Run(point.name, func(t *testing.T) {
			for _, rule := range point.rules {
				t.Run(rule.name, func(t *testing.T) {
					if rule.run == nil && len(rule.heldBy) == 0 {
						t.Fatal("nothing holds the rule")
					}
					for _, name := range rule.heldBy {
						wantTest(t, name)
						t.Log("held by internal/panel/" + name)
					}
					if rule.run != nil {
						t.Parallel()
						rule.run(t, newContractWorld(t))
					}
				})
			}
		})
	}
}

// wantTest fails unless the package before the last dot of name has the test after it.
func wantTest(t *testing.T, name string) {
	t.Helper()
	dir, test, _ := strings.Cut(name, ".")
	files, err := filepath.Glob(filepath.Join("..", filepath.FromSlash(dir), "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	declared := regexp.MustCompile(`(?m)^func ` + regexp.QuoteMeta(test) + `\(t \*testing\.T\)`)
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if declared.Match(body) {
			return
		}
	}
	t.Errorf("there is no test %s", name)
}

func userPath(id int64) string { return "/api/v1/users/" + strconv.FormatInt(id, 10) }

func contractForeignToken(t *testing.T, w *v3World) {
	path := userPath(w.addUser("anna"))
	expect(t, "its own token", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
	from := func(peer, token string) addonAnswer {
		return call(w.via(peer, true), http.MethodGet, path, "", "Authorization", bearerAccess+token)
	}
	expect(t, "its token from another address", from(v3Other, w.token), http.StatusUnauthorized, "unauthorized")
	nobodys := v3auth.AccessPrefix + strings.Repeat("b", v3auth.TokenChars-1) + "A"
	expect(t, "a token nobody was given", from(v3Peer, nobodys), http.StatusUnauthorized, "unauthorized")
	expect(t, "its bootstrap from another address", call(w.via(v3Other, true), http.MethodPost, sessionPath, sessionBody,
		"Authorization", v3auth.BootstrapScheme+v3Bootstrap(1)), http.StatusUnauthorized, "bootstrap_invalid")
}

func contractExpiredToken(t *testing.T, w *v3World) {
	path := userPath(w.addUser("anna"))
	w.clock.Add(int64(v3auth.AccessTTL.Seconds()))
	expect(t, "a token out of time", w.addon(http.MethodGet, path, ""), http.StatusUnauthorized, "token_expired")
	w.token = w.session(v3Peer, v3Bootstrap(1))
	expect(t, "the next one", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
}

func contractPastEpoch(t *testing.T, w *v3World) {
	path := userPath(w.addUser("anna"))
	past := w.token
	w.start(v3auth.SlotCurrent, 2)
	expect(t, "the token of this epoch", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
	w.token = past
	expect(t, "the token of the past one", w.addon(http.MethodGet, path, ""), http.StatusConflict, "epoch_stale")
	expect(t, "the bootstrap of the past one", w.handshake(1, sessionBody), http.StatusConflict, "epoch_stale")
}

func contractUpdatedBuild(t *testing.T, w *v3World) {
	path := userPath(w.addUser("anna"))
	if card := w.approveChoices(v3Ref, contractUpdate, w.contractChoices()); card.Version != contractVersion || card.Update == nil || card.Update.Version != contractUpdate {
		t.Fatalf("approved, the update is %+v", card.AddonInstallBrief)
	}
	expect(t, "the build before while the update waits", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
	before := w.token
	w.start(v3auth.SlotNext, 2)
	if card := w.card(); card.Version != contractUpdate || card.State != string(v3auth.InstallRunning) || card.Update != nil {
		t.Errorf("after the handshake of the update the installation is %+v", card.AddonInstallBrief)
	}
	expect(t, "the update", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
	w.token = before
	expect(t, "the build before", w.addon(http.MethodGet, path, ""), http.StatusConflict, "epoch_stale")
}

func contractForeignBuild(t *testing.T, w *v3World) {
	w.host.Run(v3IID, v3store.HostRuntime{Epoch: 2, RunningDigest: "sha256:" + strings.Repeat("ab", 32), Addr: netip.MustParseAddrPort(v3Peer).Addr()},
		secure.SHA256Hex(v3Bootstrap(2)), "")
	expect(t, "the handshake of a build nobody approved", w.handshake(2, sessionBody), http.StatusForbidden, "grant_digest")
}

func contractSuspended(t *testing.T, w *v3World) {
	path := userPath(w.addUser("anna"))
	expect(t, "the admin suspends it", w.admin(http.MethodPost, v3InstallPath+"/suspend", `{"reason": "emergency_stop"}`), http.StatusOK, "")
	expect(t, "its token", w.addon(http.MethodGet, path, ""), http.StatusUnauthorized, "unauthorized")
	got := w.handshake(1, sessionBody)
	expect(t, "its handshake", got, http.StatusForbidden, "grant_suspended")
	if got.value != "emergency_stop" {
		t.Errorf("the reason is %q", got.value)
	}
}

func contractScopeOutside(t *testing.T, w *v3World) {
	for path, scope := range map[string]string{"/api/v1/nodes": "nodes:read", "/api/v1/tariffs": "catalog:read"} {
		got := w.addon(http.MethodGet, path, "")
		expect(t, path, got, http.StatusForbidden, "scope_denied")
		if got.value != scope {
			t.Errorf("%s: the scope is %q, want %s", path, got.value, scope)
		}
	}
}

// addUserOfAnotherTariff makes a subscription outside the segment of contractChoices.
func (w *v3World) addUserOfAnotherTariff() int64 {
	w.t.Helper()
	tariff := w.insertID(`INSERT INTO tariffs (name, duration_days, created_at) VALUES ('another', 30, 1) RETURNING id`)
	u, err := w.users.Create(context.Background(), domain.CreateInput{Name: "boris", TariffID: tariff})
	if err != nil {
		w.t.Fatal(err)
	}
	return u.ID
}

func contractObjectOutside(t *testing.T, w *v3World) {
	inside, outside := w.addUser("anna"), w.addUserOfAnotherTariff()
	expect(t, "of the segment", w.addon(http.MethodGet, userPath(inside), ""), http.StatusOK, "")
	other := w.addon(http.MethodGet, userPath(outside), "")
	expect(t, "outside of it", other, http.StatusNotFound, "object_denied")
	missing := w.addon(http.MethodGet, userPath(matrixMissing), "")
	if missing.status != other.status || missing.body != other.body {
		t.Errorf("one that is not there answers %d %s, one outside %s", missing.status, missing.body, other.body)
	}
	if _, ids := readList(t, "the list", w.addon(http.MethodGet, "/api/v1/users", "")); !slices.Equal(ids, []int64{inside}) {
		t.Errorf("the list shows %v, want the one of the segment, %d", ids, inside)
	}
}

func contractEmptySegment(t *testing.T, w *v3World) {
	for _, segment := range []string{`{}`, `{"tariffs": []}`} {
		choices := `{"scopes": {"users:read": {"objects": "segment", "segment": ` + segment + `}}}`
		for what, got := range map[string]addonAnswer{
			"the window":  w.choose(v3Ref, contractUpdate, choices),
			"the install": w.approveHash(v3Ref, contractUpdate, strings.Repeat("a", 64), `, "ack": true, "choices": `+choices),
		} {
			if got.status != http.StatusUnprocessableEntity || !strings.Contains(got.body, v3consent.CodeSegmentRequired) {
				t.Errorf("%s with the segment %s: %d %s", what, segment, got.status, got.body)
			}
		}
	}
	if _, waits := w.grantSlot(v3IID, string(v3auth.SlotNext)); waits {
		t.Error("an update was approved with such a segment")
	}
}

func contractNever(t *testing.T, w *v3World) {
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, addonInstallsPath, ""},
		{http.MethodPost, v3InstallPath + "/resume", `{}`},
		{http.MethodGet, marketPath(v3Ref, "consent"), ""},
		{http.MethodPost, marketPath(v3Ref, "install"), `{"version": "` + contractUpdate + `", "consent_sha256": "` + strings.Repeat("a", 64) + `", "ack": true}`},
		{http.MethodPut, devModePath, `{}`},
		{http.MethodPost, v3CallPath, `{"method": "x", "lang": "ru"}`},
		{http.MethodGet, "/api/v1/settings", ""},
	} {
		expect(t, c.method+" "+c.path, w.addon(c.method, c.path, c.body), http.StatusForbidden, "scope_never")
	}
}

func contractTier(t *testing.T, w *v3World) {
	const scope = "traffic-control:write"
	got := w.consent(higherTier, contractVersion, "")
	expect(t, "the window of a community addon", got, http.StatusForbidden, "tier_denied")
	if got.value != scope {
		t.Errorf("the window names %q", got.value)
	}
	expect(t, "the install of it", w.approveHash(higherTier, contractVersion, strings.Repeat("a", 64), `, "ack": true`), http.StatusForbidden, "tier_denied")

	// The admin's own goes the same way with one call of the installer: only a process of his own and
	// only in his developer mode has the scope (Р23).
	local := func(runtime v3trusttest.Doc) (v3consent.ConsentWindow, error) {
		t.Helper()
		m := contractAsk(t, "higher-tier")
		m["ref"], m["version"], m["runtime"] = "local/mine", contractVersion, runtime
		v, err := v3trust.LinkLocal(v3trusttest.Write(m), nil)
		if err != nil {
			t.Fatal(err)
		}
		return w.installer().Window(context.Background(), v3install.Request{Version: v, By: 1}, spec.LangEn)
	}
	external := v3trusttest.Doc{"type": "external"}
	container := v3trusttest.Doc{"type": "container", "image": "ghcr.io/me/mine", "digest": v3trusttest.Digest("local/mine", contractVersion)}
	denied := func(what string, runtime v3trusttest.Doc) {
		t.Helper()
		if _, err := local(runtime); err == nil {
			t.Errorf("%s has the scope", what)
		} else if status, code := giveRefusal(err); status != http.StatusForbidden || code != "tier_denied" {
			t.Errorf("%s: %v", what, err)
		}
	}
	denied("a process of his without the mode", external)
	w.devModeOn()
	denied("a container of his in the mode", container)
	if win, err := local(external); err != nil || win.DevUntil == nil {
		t.Errorf("a process of his in the mode: %+v, %v", win.DevUntil, err)
	}
}

// told is the grant as the handshake tells it.
type told struct {
	Features []string `json:"features"`
	Grant    struct {
		DeniedOptional []string `json:"denied_optional"`
		Inactive       []struct{ Point, Scope, Reason string }
		Scopes         []toldScope
	}
}

type toldScope struct {
	Scope, Objects string
	Limits         map[string]int64
	Lists          map[string][]int64
	Ranges         map[string]v3auth.PriceRanges
}

// tells is what the panel tells the addon that shakes hands with body.
func (w *v3World) tells(body string) told {
	w.t.Helper()
	got := w.handshake(1, body)
	expect(w.t, "the handshake", got, http.StatusOK, "")
	return decoded[told](w.t, got)
}

func contractChosenGrant(t *testing.T, w *v3World) {
	tariff := w.firstTariff()
	want := map[string]toldScope{
		"users:read":           {Objects: "segment"},
		"users:write":          {Objects: "all", Limits: map[string]int64{"changes_per_day": 50}},
		"users:moderate":       {Objects: "all", Limits: map[string]int64{"actions_per_day": 2}},
		"users:grant":          {Objects: "event", Limits: map[string]int64{"days_per_day": 30, "bytes_per_day": 0, "switches_per_day": 0}},
		"events.payments:read": {Objects: "all"},
		"users:create":         {Limits: map[string]int64{"users_per_day": 5}, Lists: map[string][]int64{"tariffs": {tariff}}},
		"catalog:write": {Objects: "own", Limits: map[string]int64{"changes_per_day": 10},
			// A range the admin did not choose opens no price.
			Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {"RUB": {Min: 10000, Max: 50000}}, "package_price_per_gib_bounds": {}}},
	}
	for _, s := range w.tells(sessionBody).Grant.Scopes {
		expected, ok := want[s.Scope]
		expected.Scope = s.Scope
		if !ok || !reflect.DeepEqual(s, expected) {
			t.Errorf("the grant has %+v, want %+v", s, expected)
		}
		delete(want, s.Scope)
	}
	for scope := range want {
		t.Errorf("the grant has no %s", scope)
	}
}

func contractBudget(t *testing.T, w *v3World) {
	reset := userPath(w.addUser("anna")) + "/reset-connections"
	expect(t, "the first", w.addon(http.MethodPost, reset, `{}`), http.StatusOK, "")
	expect(t, "the second", w.addon(http.MethodPost, reset, `{}`), http.StatusOK, "")
	got := w.addon(http.MethodPost, reset, `{}`)
	expect(t, "the third", got, http.StatusTooManyRequests, "budget_exhausted")
	if wait, err := strconv.Atoi(got.retryAfter); err != nil || wait <= 0 || got.value != "actions_per_day" {
		t.Errorf("the third: the budget %q, Retry-After %q", got.value, got.retryAfter)
	}
}

func contractIdempotency(t *testing.T, w *v3World) {
	id := w.addUser("anna")
	key := []string{idempotencyHeader, "job:rename:1"}
	first := w.addon(http.MethodPatch, userPath(id), `{"name": "vera"}`, key...)
	expect(t, "the first", first, http.StatusOK, "")
	expect(t, "the admin renames it", w.admin(http.MethodPatch, userPath(id), `{"name": "galina"}`), http.StatusOK, "")
	if again := w.addon(http.MethodPatch, userPath(id), `{"name": "vera"}`, key...); again.status != first.status || again.body != first.body {
		t.Errorf("again: %d %s, want the first answer", again.status, again.body)
	}
	expect(t, "with another body", w.addon(http.MethodPatch, userPath(id), `{"name": "dina"}`, key...), http.StatusUnprocessableEntity, "idempotency_mismatch")
	if n := w.count(`SELECT count(*) FROM users WHERE id = $1 AND name = 'galina'`, id); n != 1 {
		t.Error("a repeated key changed the subscription again")
	}
}

// paid writes a payment of the subscription user into the feed.
func (w *v3World) paid(user int64) {
	w.t.Helper()
	if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		return feed.Emit(context.Background(), q, w.now(), events.PaymentPaid, user, 0, events.Payment{PaymentID: user, Kind: "new", Provider: "stars", Amount: 100, Currency: "XTR"}, "")
	}); err != nil {
		w.t.Fatal(err)
	}
}

const pollEvents = `{"lanes": ["events"], "max": 100, "wait_ms": 0}`

// polledEvents are the items of the events lane the addon gets now.
func (w *v3World) polledEvents() []polledItem {
	w.t.Helper()
	got, items := w.poll(pollEvents)
	expect(w.t, "the poll", got, http.StatusOK, "")
	return items
}

// leaseOver ends the lease of the batch the addon has: the minute of it goes by the clock of the system.
func (w *v3World) leaseOver() {
	w.exec(`UPDATE addon_event_cursors SET leased_at = 1, lease_expires_at = 2 WHERE iid = $1 AND lease IS NOT NULL`, v3IID)
}

func contractRedelivery(t *testing.T, w *v3World) {
	w.paid(w.addUser("anna"))
	first := w.polledEvents()
	if len(first) != 1 || first[0].Kind != "event" {
		t.Fatalf("the poll got %+v", first)
	}
	if held := w.polledEvents(); len(held) != 0 {
		t.Errorf("under its lease the batch comes to another poll: %+v", held)
	}
	w.leaseOver()
	again := w.polledEvents()
	if len(again) != 1 || string(again[0].ID) != string(first[0].ID) || string(again[0].Body) != string(first[0].Body) || again[0].Lease == first[0].Lease {
		t.Fatalf("again it got %+v, first %+v", again, first)
	}
	expect(t, "the ack", w.addon(http.MethodPost, addonInboxPath+"/ack", `{"lane": "events", "upto": `+string(again[0].ID)+`}`), http.StatusOK, "")
	w.leaseOver()
	if after := w.polledEvents(); len(after) != 0 {
		t.Errorf("after the ack it got %+v", after)
	}
}

// The accruals by an event wait for the budgets of a body (step5-plan.md, section 7), so the action is
// the one of users:grant without one: to take the next tariff away.
func contractActionByEvent(t *testing.T, w *v3World) {
	payer, other := w.addUser("anna"), w.addUser("boris")
	next := fmt.Sprintf(`{"tariff_id": %d}`, w.firstTariff())
	set := func() {
		t.Helper()
		for _, id := range []int64{payer, other} {
			expect(t, "the admin sets the next tariff", w.admin(http.MethodPut, userPath(id)+"/next-tariff", next), http.StatusOK, "")
		}
	}
	left := func(id int64) int64 { return w.count(`SELECT count(*) FROM user_next_tariffs WHERE user_id = $1`, id) }
	set()
	w.paid(payer)
	items := w.polledEvents()
	if len(items) != 1 {
		t.Fatalf("the poll got %+v", items)
	}
	unset := func(id int64, key string) addonAnswer {
		return w.addon(http.MethodDelete, userPath(id)+"/next-tariff", "", idempotencyHeader, key)
	}
	key := v3auth.EventKeyPrefix + string(items[0].ID) + ":0"
	expect(t, "without an event", unset(payer, "job:1"), http.StatusNotFound, "object_denied")
	expect(t, "of a subscription the event is not of", unset(other, key), http.StatusNotFound, "object_denied")
	expect(t, "by the event", unset(payer, key), http.StatusNoContent, "")
	if left(payer) != 0 || left(other) != 1 {
		t.Fatalf("the payer has %d next tariffs, the other %d", left(payer), left(other))
	}
	set()
	w.leaseOver()
	if again := w.polledEvents(); len(again) != 1 || string(again[0].ID) != string(items[0].ID) {
		t.Fatalf("delivered again: %+v", again)
	}
	expect(t, "for the event delivered again", unset(payer, key), http.StatusNoContent, "")
	if left(payer) != 1 {
		t.Error("the action was done again")
	}
	expect(t, "by an event nobody delivered", unset(payer, v3auth.EventKeyPrefix+"9000000:0"), http.StatusNotFound, "object_denied")
}

func contractGap(t *testing.T, w *v3World) {
	user := w.addUser("anna")
	w.paid(user)
	read := w.polledEvents()
	if len(read) != 1 {
		t.Fatalf("the poll got %+v", read)
	}
	expect(t, "the ack", w.addon(http.MethodPost, addonInboxPath+"/ack", `{"lane": "events", "upto": `+string(read[0].ID)+`}`), http.StatusOK, "")
	w.paid(user)
	if _, err := feed.Prune(context.Background(), w.st.Q, w.now().Add(events.Retention+time.Hour)); err != nil {
		t.Fatal(err)
	}
	w.paid(user)
	items := w.polledEvents()
	if len(items) != 2 || items[0].Kind != "gap" || items[1].Kind != "event" {
		t.Fatalf("after the pruning the poll got %+v", items)
	}
	var gap struct{ After, Resume int64 }
	if err := json.Unmarshal(items[0].Body, &gap); err != nil {
		t.Fatal(err)
	}
	if strconv.FormatInt(gap.After, 10) != string(read[0].ID) || strconv.FormatInt(gap.Resume-1, 10) != string(items[0].ID) || gap.Resume <= gap.After+1 {
		t.Errorf("the gap is %+v with the id %s, the last event read %s", gap, items[0].ID, read[0].ID)
	}
	expect(t, "the ack of the gap", w.addon(http.MethodPost, addonInboxPath+"/ack", `{"lane": "events", "upto": `+string(items[0].ID)+`}`), http.StatusOK, "")
	w.leaseOver()
	if rest := w.polledEvents(); len(rest) != 1 || string(rest[0].ID) != string(items[1].ID) {
		t.Errorf("after the ack of the gap the poll got %+v, want the event %s", rest, items[1].ID)
	}
}

func contractUnknownFields(t *testing.T, w *v3World) {
	expect(t, "session", w.handshake(1, `{"sdk": "go/9.0.0", "addon_api": ["3.0", "3.9"], "features": ["telepathy"], "mood": {"new": "field"}}`), http.StatusOK, "")
	w.paid(w.addUser("anna"))
	got, items := w.poll(`{"lanes": ["events", "holograms", "payments"], "max": 8, "wait_ms": 0, "priority": "high"}`)
	expect(t, "poll", got, http.StatusOK, "")
	if len(items) != 1 {
		t.Fatalf("a poll with an unknown lane got %+v", items)
	}
	expect(t, "ack", w.addon(http.MethodPost, addonInboxPath+"/ack", `{"lane": "events", "upto": `+string(items[0].ID)+`, "note": "?"}`), http.StatusOK, "")

	p := w.polling(`{"lanes": ["interactive", "holograms"], "max": 1, "wait_ms": 25000}`)
	w.served("interactive")
	called := make(chan addonAnswer, 1)
	go func() { called <- w.admin(http.MethodPost, v3CallPath, `{"method": "summary", "lang": "ru"}`) }()
	items = polledItems(t, within(t, p))
	if len(items) != 1 {
		t.Fatalf("the poll got %+v", items)
	}
	expect(t, "answer", w.addon(http.MethodPost, addonInboxPath+"/"+items[0].Lease, `{"ok": true, "result": {"total": 12}, "took_ms": 5}`), http.StatusNoContent, "")
	if page := <-called; page.status != http.StatusOK || !strings.Contains(page.body, `"total":12`) {
		t.Errorf("the page got %d %s", page.status, page.body)
	}
	expect(t, "status", w.addon(http.MethodPost, addonStatusPath, `{"status": "ok", "uptime_s": 5}`), http.StatusNoContent, "")
}

// pageCall is a call of the addon's page that waits no longer than the least deadline.
const pageCall = `{"method": "summary", "lang": "ru", "deadline_ms": 300}`

func contractDeadline(t *testing.T, w *v3World) {
	p := w.polling(`{"lanes": ["interactive"], "max": 1, "wait_ms": 25000}`)
	w.served("interactive")
	expect(t, "a call the addon does not answer", w.admin(http.MethodPost, v3CallPath, pageCall), http.StatusGatewayTimeout, "addon_timeout")
	items := polledItems(t, within(t, p))
	if len(items) != 1 {
		t.Fatalf("the poll got %+v", items)
	}
	expect(t, "its answer past the deadline", w.addon(http.MethodPost, addonInboxPath+"/"+items[0].Lease, `{"ok": true}`), http.StatusNotFound, "lease_unknown")
}

func contractUnavailable(t *testing.T, w *v3World) {
	got := w.admin(http.MethodPost, v3CallPath, pageCall)
	expect(t, "a call", got, http.StatusServiceUnavailable, "addon_unavailable")
	if got.retryAfter == "" {
		t.Error("no Retry-After")
	}
}

func contractStaleIndex(t *testing.T, w *v3World) {
	path := userPath(w.addUser("anna"))
	w.clock.Add(int64((30 * 24 * time.Hour).Seconds()))
	w.exec(`UPDATE sessions SET expires_at = $1, last_seen_at = $2`, w.now().Add(time.Hour).Unix(), w.now().Unix())
	for what, got := range map[string]addonAnswer{
		"the window of an update":  w.consent(v3Ref, contractUpdate, ""),
		"the install of an update": w.approveHash(v3Ref, contractUpdate, strings.Repeat("a", 64), `, "ack": true`),
	} {
		expect(t, what, got, http.StatusServiceUnavailable, "catalog_stale")
		if got.retryAfter == "" {
			t.Errorf("%s: no Retry-After", what)
		}
	}
	w.token = w.session(v3Peer, v3Bootstrap(1))
	expect(t, "what is installed works on", w.addon(http.MethodGet, path, ""), http.StatusOK, "")
}

func contractLaterAddon(t *testing.T, w *v3World) {
	for ref, wants := range map[string]string{laterMinor: "addon-api 3.1", laterFeature: "time.travel"} {
		for what, got := range map[string]addonAnswer{
			"the window":  w.consent(ref, contractVersion, ""),
			"the install": w.approveHash(ref, contractVersion, strings.Repeat("a", 64), `, "ack": true`),
		} {
			expect(t, what+" of "+ref, got, http.StatusConflict, "panel_outdated")
			if got.value != wants {
				t.Errorf("%s of %s wants %q, not %s", what, ref, got.value, wants)
			}
		}
	}
}

func contractInactive(t *testing.T, w *v3World) {
	const want = "contributes.jobs phase, scope bot:send phase, contributes.holograms unsupported, scope holograms:project unsupported"
	card := w.approveChoices(laterParts, contractVersion, `{}`)
	w.runs(card.IID, string(v3auth.SlotCurrent), 1)
	got := call(w.via(v3Other, true), http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(11))
	expect(t, "the handshake", got, http.StatusOK, "")
	tells := decoded[told](t, got)
	inactive := make([]string, 0, len(tells.Grant.Inactive))
	for _, in := range tells.Grant.Inactive {
		what := "contributes." + in.Point
		if in.Scope != "" {
			what = "scope " + in.Scope
		}
		inactive = append(inactive, what+" "+in.Reason)
	}
	wanted := strings.Split(want, ", ")
	slices.Sort(inactive)
	slices.Sort(wanted)
	if !slices.Equal(inactive, wanted) {
		t.Errorf("inactive are %q, want %q", inactive, wanted)
	}
	if len(tells.Grant.Scopes) != 1 || tells.Grant.Scopes[0].Scope != "users:read" {
		t.Errorf("the scopes are %+v, want users:read alone", tells.Grant.Scopes)
	}
	var session struct{ Token string }
	if err := json.Unmarshal([]byte(got.body), &session); err != nil {
		t.Fatal(err)
	}
	expect(t, "what works", call(w.via(v3Other, true), http.MethodGet, userPath(w.addUser("anna")), "", "Authorization", bearerAccess+session.Token), http.StatusOK, "")
}

func contractFeatures(t *testing.T, w *v3World) {
	for names, want := range map[string][]string{
		`["kv.batch", "inbox.batch", "bot.router", "relay", "telepathy"]`: {"inbox.batch", "kv.batch"},
		`["telepathy"]`: {},
		`[]`:            {},
	} {
		if got := w.tells(`{"sdk": "go/1.0.0", "addon_api": ["3.0", "3.4"], "features": ` + names + `}`).Features; got == nil || !slices.Equal(got, want) {
			t.Errorf("of %s both have %q, want %q", names, got, want)
		}
	}
}

// contractClock is the clock of the world for the health of its addons.
type contractClock struct {
	wokenClock
	w *v3World
}

func (c contractClock) Now() time.Time { return c.w.now() }

func contractDeniedOptional(t *testing.T, w *v3World) {
	if got := w.tells(sessionBody).Grant.DeniedOptional; !slices.Equal(got, []string{"catalog:read"}) {
		t.Fatalf("the handshake tells of %q denied", got)
	}
	healths := inbox.NewHealths(w.inbox, w.runtimes, nil, contractClock{w: w})
	well := func(when string) {
		t.Helper()
		got, _ := w.poll(`{"lanes": ["control", "interactive", "events"], "max": 8, "wait_ms": 0}`)
		expect(t, "the poll "+when, got, http.StatusOK, "")
		health, err := healths.Health(context.Background(), v3IID)
		if err != nil || len(health.Degraded) != 0 || len(health.Lanes) != 2 || health.Shown(health.State) != v3auth.InstallRunning {
			t.Errorf("%s the addon does so: %+v, %v", when, health, err)
		}
	}
	well("before the call")
	got := w.addon(http.MethodGet, "/api/v1/tariffs", "")
	expect(t, "a call of the denied scope", got, http.StatusForbidden, "scope_denied")
	if got.value != "catalog:read" {
		t.Errorf("the scope is %q", got.value)
	}
	well("after it")
}
