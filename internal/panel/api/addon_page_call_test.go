package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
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
	"mikan/internal/panel/settings"
	"mikan/internal/panel/support"
)

// pollInteractive holds a poll of the addon's interactive lane until ctx ends, as its SDK does, and
// returns once the lane is live. The channel gives what the poll got and closes with it.
func (w *v3World) pollInteractive(ctx context.Context) <-chan inbox.Item {
	w.t.Helper()
	credential := inbox.Credential{Token: w.token, Peer: netip.MustParseAddrPort(v3Peer).Addr()}
	grantee, err := inbox.TokenGrantees{Tokens: w.tokens}.Grantee(ctx, credential)
	if err != nil {
		w.t.Fatal(err)
	}
	items := make(chan inbox.Item, 1)
	go func() {
		defer close(items)
		got, err := w.inbox.Poll(ctx, inbox.PollRequest{Grantee: grantee, ReadAt: time.Now(), Credential: credential, Lanes: []string{pageCallLane},
			Max: 1, Wait: 25 * time.Second})
		if err == nil && len(got) == 1 {
			items <- got[0]
		}
	}()
	for range 5000 {
		if w.inbox.Live(v3IID, pageCallLane) {
			return items
		}
		time.Sleep(time.Millisecond)
	}
	w.t.Fatal("the poll does not serve its lane")
	return nil
}

// callPage calls the page settings with body while the addon is there to answer it with answer, and
// gives what the caller got and the item the addon did.
func (w *v3World) callPage(as caller, body string, answer inbox.Answer) (addonAnswer, inbox.Item) {
	w.t.Helper()
	items := w.pollInteractive(w.t.Context())
	served := make(chan inbox.Item, 1)
	go func() {
		item := <-items
		if err := w.inbox.Answer(v3IID, item.Lease, answer); err != nil {
			w.t.Errorf("the addon's answer: %v", err)
		}
		served <- item
	}()
	got := as(http.MethodPost, v3CallPath, body)
	if got.status != http.StatusOK {
		w.t.Fatalf("the call: %d %s", got.status, got.body)
	}
	return got, <-served
}

// callerOf is who the addon was told calls, and the page.
type callerOf struct {
	Page   string
	Caller struct {
		AdminRef string `json:"admin_ref"`
		Role     string
		Lang     string
	}
}

var adminRef = regexp.MustCompile(`^adm_[A-Z2-7]{20}$`)

// contextOf reads ctx of an item; a member the contract has not fails.
func contextOf(t *testing.T, item inbox.Item) callerOf {
	t.Helper()
	var got callerOf
	d := json.NewDecoder(strings.NewReader(string(item.Ctx)))
	d.DisallowUnknownFields()
	if err := d.Decode(&got); err != nil {
		t.Fatalf("ctx %s: %v", item.Ctx, err)
	}
	return got
}

// A call of a page is an item ui.rpc of the interactive lane with the frame's method and params as
// they are and the panel's word of the page and its caller, whatever the frame says of them. The
// caller gets the addon's answer, its own failure as one too (§8.6).
func TestPageCallReachesTheAddon(t *testing.T) {
	w := newPagesWorld(t)
	got, item := w.callPage(w.asAdmin, `{"method": "summary.all_v-2", "params": {"b": [1.10, "<x>"], "a": null, "caller": {"role": "root"}}, "lang": "ru"}`,
		inbox.Answer{OK: true, Result: json.RawMessage(`{"total": 12}`)})
	if got.body != "{\"ok\":true,\"result\":{\"total\":12}}\n" {
		t.Errorf("answer %s", got.body)
	}
	if item.Lane != "interactive" || item.Kind != "ui.rpc" || !strings.HasPrefix(item.ID.String(), "item_") {
		t.Errorf("item %+v", item)
	}
	if item.DeadlineMS > 10_000 || item.DeadlineMS < 5000 {
		t.Errorf("deadline %d ms, want the 10 seconds of a call that asks for none", item.DeadlineMS)
	}
	if want := `{"method":"summary.all_v-2","params":{"b":[1.10,"\u003cx\u003e"],"a":null,"caller":{"role":"root"}}}`; string(item.Body) != want {
		t.Errorf("body %s, want %s", item.Body, want)
	}
	if c := contextOf(t, item); c.Page != "settings" || !adminRef.MatchString(c.Caller.AdminRef) || c.Caller.Role != "owner" || c.Caller.Lang != "ru" {
		t.Errorf("ctx %s", item.Ctx)
	}

	failed, item := w.callPage(w.asAdmin, `{"method": "x", "lang": "en", "deadline_ms": 15000}`, inbox.Answer{Error: &inbox.AnswerError{Code: "partner_down", Retry: true}})
	if failed.body != "{\"ok\":false,\"error\":{\"code\":\"partner_down\",\"retry\":true}}\n" {
		t.Errorf("a failure of the addon's: %s", failed.body)
	}
	if string(item.Body) != `{"method":"x","params":{}}` || item.DeadlineMS <= 10_000 || item.DeadlineMS > 15_000 || contextOf(t, item).Caller.Lang != "en" {
		t.Errorf("a call without params and with a deadline: %s, %d ms, ctx %s", item.Body, item.DeadlineMS, item.Ctx)
	}
}

// The forms of a call the panel does not take: who calls is no member of it.
func TestPageCallForms(t *testing.T) {
	w := newPagesWorld(t)
	for name, body := range map[string]string{
		"no method": `{"lang": "ru"}`, "an empty method": `{"method": "", "lang": "ru"}`, "a method of a path": `{"method": "a/b", "lang": "ru"}`,
		"a long method": fmt.Sprintf(`{"method": %q, "lang": "ru"}`, strings.Repeat("a", 65)), "no language": `{"method": "x"}`,
		"another language": `{"method": "x", "lang": "de"}`, "a short deadline": `{"method": "x", "lang": "ru", "deadline_ms": 299}`,
		"a long deadline": `{"method": "x", "lang": "ru", "deadline_ms": 15001}`, "params too deep for a poll": `{"method": "x", "lang": "ru", "params": ` + strings.Repeat("[", 9000) + strings.Repeat("]", 9000) + `}`,
		"a caller": `{"method": "x", "lang": "ru", "caller": {"role": "owner"}}`,
	} {
		if got := w.asAdmin(http.MethodPost, v3CallPath, body); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	// The SDK names methods of its own: every one of 64 of these characters gets to the addon.
	taken := fmt.Sprintf(`{"method": %q, "lang": "ru"}`, "_.-A9"+strings.Repeat("z", 59))
	expect(t, "a method of 64", w.asAdmin(http.MethodPost, v3CallPath, taken), http.StatusServiceUnavailable, "addon_unavailable")
}

// The addon knows its admin by a handle of its own, the same at each call, and an operator of his by
// another one for each access he was given, so that it never takes an operator for the admin (§8.6).
func TestPageCallNamesItsCaller(t *testing.T) {
	w := newPagesWorld(t)
	refs := map[string]string{}
	caller := func(name string, as caller, role string) {
		t.Helper()
		_, item := w.callPage(as, `{"method": "x", "lang": "ru"}`, inbox.Answer{OK: true})
		c := contextOf(t, item).Caller
		if c.Role != role || !adminRef.MatchString(c.AdminRef) {
			t.Errorf("%s: %+v", name, c)
		}
		refs[name] = c.AdminRef
	}
	caller("the admin", w.asAdmin, "owner")
	caller("the admin again", w.asAdmin, "owner")
	caller("an operator", w.operator(support.CreateInput{Level: support.LevelView}), "support")
	caller("an operator of a later access", w.operator(support.CreateInput{Level: support.LevelChange}), "support")
	if refs["the admin"] != refs["the admin again"] {
		t.Errorf("the admin's handle changes: %v", refs)
	}
	if refs["the admin"] == refs["an operator"] || refs["an operator"] == refs["an operator of a later access"] {
		t.Errorf("one handle of two: %v", refs)
	}
}

// Without a poll of the addon's the caller is told so at once and when to come again; an item it took
// and did not answer times out (§12.4). An addon that does not act by its grant takes no call though
// a poll of its is there still.
func TestPageCallWithoutAnAnswer(t *testing.T) {
	w := newPagesWorld(t)
	const body = `{"method": "x", "lang": "ru", "deadline_ms": 300}`
	unavailable := func(what string) {
		t.Helper()
		got := w.asAdmin(http.MethodPost, v3CallPath, body)
		expect(t, what, got, http.StatusServiceUnavailable, "addon_unavailable")
		if got.retryAfter != "5" {
			t.Errorf("%s: Retry-After %q", what, got.retryAfter)
		}
	}
	unavailable("no poll")
	items := w.pollInteractive(t.Context())
	expect(t, "taken, not answered", w.asAdmin(http.MethodPost, v3CallPath, body), http.StatusGatewayTimeout, "addon_timeout")
	if _, took := <-items; !took {
		t.Error("the addon got no item")
	}
	items = w.pollInteractive(t.Context())
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
	unavailable("suspended")
	select {
	case item := <-items:
		t.Errorf("a suspended addon got %+v", item)
	default:
	}
}

// What an addon would get in a call is held to the panel's credentials, by their shape and, for those
// no one can guess, by value (§10.5): wherever in the call it is and however it is written, the
// refusal says where and never what, and the call goes no further.
func TestPageCallCarriesNoCredential(t *testing.T) {
	w := newPagesWorld(t)
	w.addUser("anna")
	var subToken string
	if err := w.st.DB.QueryRow(`SELECT sub_token FROM users`).Scan(&subToken); err != nil {
		t.Fatal(err)
	}
	w.pollInteractive(t.Context()) // an addon that takes no work gets no call looked through
	apiKey, session := "mk_"+strings.Repeat("a1B2", 10), "mat_"+strings.Repeat("a", 43)
	for name, c := range map[string]struct{ secret, body, at string }{
		"an API key":              {apiKey, `{"method": "x", "params": {"smtp": [{"token": "` + apiKey + `"}]}, "lang": "ru"}`, "body.params.smtp[0].token"},
		"in a sentence":           {apiKey, `{"method": "x", "params": "my key is ` + apiKey + `, use it", "lang": "ru"}`, "body.params"},
		"written with an escape":  {apiKey, `{"method": "x", "params": {"k": "\u006d` + apiKey[1:] + `"}, "lang": "ru"}`, "body.params.k"},
		"percent-encoded":         {apiKey, `{"method": "x", "params": {"k": "%6d` + apiKey[1:] + `"}, "lang": "ru"}`, "body.params.k"},
		"as a key of an object":   {apiKey, `{"method": "x", "params": {"` + apiKey + `": 1}, "lang": "ru"}`, "body.params"},
		"as the method":           {session, `{"method": "` + session + `", "lang": "ru"}`, "body.method"},
		"the token of a bot":      {"", `{"method": "x", "params": {"bot": "123456789:` + strings.Repeat("A", 35) + `"}, "lang": "ru"}`, "body.params.bot"},
		"a subscription's, alive": {subToken, `{"method": "x", "params": {"sub": "` + subToken + `"}, "lang": "ru"}`, "body.params.sub"},
	} {
		got := w.asAdmin(http.MethodPost, v3CallPath, c.body)
		expect(t, name, got, http.StatusForbidden, "admin_credential_refused")
		if !strings.Contains(got.body, `"location":"`+c.at+`"`) || c.secret != "" && strings.Contains(got.body, c.secret) {
			t.Errorf("%s: %s, want the place %s and not the secret", name, got.body, c.at)
		}
	}
	// Of two members of one name only one would be looked at: neither gets through.
	twice := w.asAdmin(http.MethodPost, v3CallPath, `{"method": "x", "params": {"k": "`+apiKey+`", "k": "v"}, "lang": "ru"}`)
	expect(t, "two members of one name", twice, http.StatusBadRequest, "validation failed")
	// A password an admin chose could be guessed call by call: it is not held to that.
	if err := settings.Set(t.Context(), settings.New(w.st.Q), "tg_backup_password", "correct-horse-battery-staple"); err != nil {
		t.Fatal(err)
	}
	guess := w.asAdmin(http.MethodPost, v3CallPath, `{"method": "x", "params": "correct-horse-battery-staple", "lang": "ru", "deadline_ms": 300}`)
	if guess.status == http.StatusForbidden {
		t.Errorf("a guess of the admin's password is answered: %s", guess.body)
	}
	words := make([]string, 0, 10_001)
	for i := range cap(words) {
		words = append(words, fmt.Sprintf("word-%012d", i))
	}
	expect(t, "more than can be looked through", w.asAdmin(http.MethodPost, v3CallPath, `{"method": "x", "params": "`+strings.Join(words, " ")+`", "lang": "ru"}`),
		http.StatusRequestEntityTooLarge, "body_too_large")
}

// What a page's calls may cost the panel is bounded by the panel (§8.6): how many an installation makes
// a second, how large each is, and that one its addon would not get is not looked through.
func TestPageCallsAreBounded(t *testing.T) {
	w := newPagesWorld(t)
	const body = `{"method": "x", "lang": "ru"}`
	atOnce := func(body string) addonAnswer {
		t.Helper()
		w.clock.Add(-1) // the moment of the call before
		return w.asAdmin(http.MethodPost, v3CallPath, body)
	}
	w.asAdmin(http.MethodPost, v3CallPath, body)
	for range v3auth.CallRates().RPS - 1 {
		expect(t, "within the rate", atOnce(body), http.StatusServiceUnavailable, "addon_unavailable")
	}
	over := atOnce(body)
	expect(t, "past the rate", over, http.StatusTooManyRequests, "rate_limited")
	if over.retryAfter != "1" {
		t.Errorf("Retry-After %q", over.retryAfter)
	}
	expect(t, "a second later", w.asAdmin(http.MethodPost, v3CallPath, body), http.StatusServiceUnavailable, "addon_unavailable")

	large := `{"method": "x", "params": "` + strings.Repeat("a", pageCallBodyMax) + `", "lang": "ru"}`
	if got := w.asAdmin(http.MethodPost, v3CallPath, large); got.status != http.StatusRequestEntityTooLarge {
		t.Errorf("a large call: %d %s", got.status, got.body)
	}
	unread := `{"method": "x", "params": "mk_` + strings.Repeat("a1B2", 10) + `", "lang": "ru"}`
	expect(t, "a key no addon would get", w.asAdmin(http.MethodPost, v3CallPath, unread), http.StatusServiceUnavailable, "addon_unavailable")
}

// However often a page calls and whatever its author names its methods, what the operator himself did
// stays in the grant's card, and the journal gets a few lines a minute: the calls of one method are one
// line with their number, none of them lost.
func TestPageCallsLeaveTheOperatorsActionsInSight(t *testing.T) {
	w := newPagesWorld(t)
	operator := w.operator(support.CreateInput{Level: support.LevelChange})
	expect(t, "the operator's folder", operator(http.MethodPost, "/api/v1/folders", `{"name": "VIP"}`), http.StatusCreated, "")
	callMethod := func(method string) {
		t.Helper()
		w.clock.Add(-1) // the minute stands still
		w.callPage(operator, `{"method": "`+method+`", "lang": "ru"}`, inbox.Answer{OK: true})
	}
	const repeats, named = 3, 25
	for range repeats {
		callMethod("summary")
	}
	w.clock.Add(1) // past the rate of a second
	for i := range named {
		if i == named/2 {
			w.clock.Add(1)
		}
		callMethod(fmt.Sprintf("method-%d", i))
	}
	lines := func() int64 { return w.count(`SELECT count(*) FROM audit_log WHERE action = $1`, pageCallAction) }
	if n := lines(); n != pageCallMethodsMax+1 {
		t.Errorf("%d lines in a minute", n)
	}
	w.clock.Add(int64(pageCallLine/time.Second) + 1)
	callMethod("summary")
	if n := lines(); n != pageCallMethodsMax+2 {
		t.Errorf("%d lines with the next minute's", n)
	}

	got := w.asAdmin(http.MethodGet, "/api/v1/support/grants", "")
	expect(t, "the card", got, http.StatusOK, "")
	var card struct {
		Actions   []AuditEntry     `json:"actions"`
		PageCalls []AddonPageCalls `json:"page_calls"`
	}
	if err := json.Unmarshal([]byte(got.body), &card); err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, a := range card.Actions {
		actions = append(actions, a.Action)
	}
	if !slices.Equal(actions, []string{"folder.create", "support.enter", "support.grant"}) {
		t.Errorf("the actions of the card: %v", actions)
	}
	calls := map[string]int64{}
	for _, c := range card.PageCalls {
		if c.IID != v3IID || c.Page != "settings" || c.LastAt.Before(v3Start) {
			t.Errorf("the calls of %+v", c)
		}
		calls[c.Method] = c.Calls
	}
	if first := card.PageCalls[0].Method; first != "summary" || calls["summary"] != repeats+1 || calls["method-0"] != 1 || calls[otherMethods] != named-(pageCallMethodsMax-1) {
		t.Errorf("the page calls of the card, %s first: %v", first, calls)
	}
}

// An operator's calls are in the journal, with the page and the method and never the params,
// before the addon gets it; the admin's own are not (§8.6). One the journal does not take is not made.
func TestOperatorsPageCallIsInTheJournal(t *testing.T) {
	w := newPagesWorld(t)
	const body = `{"method": "summary", "params": {"note": "words of the page"}, "lang": "en"}`
	w.callPage(w.asAdmin, body, inbox.Answer{OK: true})
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action LIKE 'addon.page%'`); n != 0 {
		t.Errorf("%d lines of the admin's own call", n)
	}
	operator := w.operator(support.CreateInput{Level: support.LevelView})
	got, _ := w.callPage(operator, body, inbox.Answer{OK: true, Result: json.RawMessage(`{"note": "Anna, +7 900", "total": 12}`)})
	// The admin does not show him the clients: what names one is empty in an addon's words too.
	if got.body != `{"ok":true,"result":{"note":"","total":12}}` {
		t.Errorf("an operator got %s", got.body)
	}
	var details string
	if err := w.st.DB.QueryRow(`SELECT details FROM audit_log WHERE action = 'addon.page_call' AND target_type = 'addon' AND target_id = $1
		AND admin_id IS NULL AND ip IS NOT NULL`, v3IID).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^\{"actor":"support:\d+","page":"settings","method":"summary","calls":1,"last_at":\d+\}$`).MatchString(details) {
		t.Errorf("the line of an operator's call: %s", details)
	}
	w.exec(`ALTER TABLE audit_log ADD CONSTRAINT full_journal CHECK (action <> 'addon.page_call') NOT VALID`)
	items := w.pollInteractive(t.Context())
	if got := operator(http.MethodPost, v3CallPath, body); got.status != http.StatusInternalServerError {
		t.Errorf("a call the journal does not take: %d %s", got.status, got.body)
	}
	select {
	case item := <-items:
		t.Errorf("the addon got %+v", item)
	default:
	}
}

// The forms of a call are the contract's: the lane, the bounds of the deadline and what ctx tells.
func TestPageCallKeepsToTheContract(t *testing.T) {
	kind, ok := spec.InboxKinds[pageCallKind]
	if !ok || kind.Lane != pageCallLane || kind.DeadlineMS.Default != 10_000 {
		t.Fatalf("ui.rpc is %+v", kind)
	}
	body, _ := reflect.TypeFor[addonPageCallInput]().FieldByName("Body")
	deadline, _ := body.Type.FieldByName("DeadlineMS")
	if deadline.Tag.Get("minimum") != strconv.Itoa(kind.DeadlineMS.Min) || deadline.Tag.Get("maximum") != strconv.Itoa(kind.DeadlineMS.Max) {
		t.Errorf("deadline_ms is %s, inbox.yaml has %+v", deadline.Tag, kind.DeadlineMS)
	}
	for _, field := range []string{"page", "caller.admin_ref", "caller.role", "caller.lang"} {
		if !slices.Contains(kind.Ctx, field) {
			t.Errorf("ctx tells %s, inbox.yaml has %v", field, kind.Ctx)
		}
	}
}
