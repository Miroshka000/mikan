package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
)

// polledItem is an item as the addon reads it off the wire.
type polledItem struct {
	ID         json.RawMessage `json:"id"`
	Lease      string          `json:"lease"`
	Lane       string          `json:"lane"`
	Kind       string          `json:"kind"`
	DeadlineMS int64           `json:"deadline_ms"`
	Body       json.RawMessage `json:"body"`
}

// poll is the addon's poll with body, and the items of its answer.
func (w *v3World) poll(body string) (addonAnswer, []polledItem) {
	w.t.Helper()
	got := w.addon(http.MethodPost, addonInboxPath+"/poll", body)
	return got, polledItems(w.t, got)
}

// polledItems are the items of the answer got to a poll, none of a refusal.
func polledItems(t *testing.T, got addonAnswer) []polledItem {
	t.Helper()
	if got.status != http.StatusOK {
		return nil
	}
	var out struct{ Items []polledItem }
	if err := json.Unmarshal([]byte(got.body), &out); err != nil || out.Items == nil {
		t.Fatalf("a poll's answer without a list of items: %s", got.body)
	}
	return out.Items
}

// polling is a poll that waits in a goroutine of its own.
func (w *v3World) polling(body string) <-chan addonAnswer {
	answered := make(chan addonAnswer, 1)
	go func() { answered <- w.addon(http.MethodPost, addonInboxPath+"/poll", body) }()
	return answered
}

// served waits until a poll of the installation serves lane.
func (w *v3World) served(lane string) {
	w.t.Helper()
	for range 10_000 {
		if w.inbox.Live(v3IID, lane) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	w.t.Fatalf("no poll serves %s", lane)
}

// within is what the poll p answered, well before the wait it asked for is over.
func within(t *testing.T, p <-chan addonAnswer) addonAnswer {
	t.Helper()
	select {
	case got := <-p:
		return got
	case <-time.After(20 * time.Second):
		t.Fatal("the poll still waits")
		return addonAnswer{}
	}
}

// ended is what a call to the addon came to.
type ended struct {
	answer inbox.Answer
	err    error
}

// asks puts an item into a lane of the installation, for the addon to answer; the lane is live.
func (w *v3World) asks(r inbox.Request) <-chan ended {
	came := make(chan ended, 1)
	go func() {
		a, err := w.inbox.Call(context.Background(), v3IID, r)
		came <- ended{a, err}
	}()
	return came
}

// withPages gives the installation pages, and with them the interactive lane.
func (w *v3World) withPages() { w.manifestBundle("sha256:" + strings.Repeat("a", 64)) }

// readsPayments gives the installation the payments of every subscriber, and with them the events
// lane, as an approval does.
func (w *v3World) readsPayments() {
	w.t.Helper()
	w.exec(`UPDATE addon_grants_v3 SET events = '{payment.paid}'`)
	w.grant(map[string]v3store.StoredPermission{"events.payments:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}, nil)
	if err := v3store.StartEventCursor(context.Background(), w.st.Q, v3IID, w.now()); err != nil {
		w.t.Fatal(err)
	}
}

// pay writes a payment into the feed.
func (w *v3World) pay(id int64) {
	w.t.Helper()
	if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		return feed.Emit(context.Background(), q, w.now(), events.PaymentPaid, 0, 555, events.Payment{PaymentID: id, Kind: "new", Provider: "stars", Amount: 100, Currency: "XTR"}, "")
	}); err != nil {
		w.t.Fatal(err)
	}
}

// An item goes to the poll that waits for it and its answer back to who asked, with fields and
// lanes of a later minor on the way: a poll, an answer and an extension pass over what they do not
// know (§14.2).
func TestAddonTakesAnItemAndAnswersIt(t *testing.T) {
	w := newV3World(t)
	w.withPages()
	p := w.polling(`{"lanes": ["interactive", "holograms", "payments"], "max": 8, "wait_ms": 25000, "priority": "high"}`)
	w.served("interactive")
	asked := w.asks(inbox.Request{ID: "call_1", Lane: "interactive", Kind: "ui.rpc", Ctx: json.RawMessage(`{"page": "settings"}`), Body: json.RawMessage(`{"method": "summary"}`)})
	got := within(t, p)
	items := polledItems(t, got)
	if len(items) != 1 {
		t.Fatalf("the poll got %d %s", got.status, got.body)
	}
	item := items[0]
	if string(item.ID) != `"call_1"` || item.Lane != "interactive" || item.Kind != "ui.rpc" || string(item.Body) != `{"method":"summary"}` ||
		!strings.Contains(got.body, `"ctx":{"page":"settings"}`) || item.DeadlineMS <= 0 || item.DeadlineMS > 10_000 {
		t.Errorf("the item is %s", got.body)
	}
	lease := addonInboxPath + "/" + item.Lease
	expect(t, "an extension of an item an admin waits for", w.addon(http.MethodPost, lease+"/extend", `{"ms": 1000, "why": "?"}`), http.StatusConflict, "lease_not_extendable")
	expect(t, "the answer", w.addon(http.MethodPost, lease, `{"ok": true, "result": {"total": 12}, "took_ms": 5}`), http.StatusNoContent, "")
	if a := <-asked; a.err != nil || !a.answer.OK || string(a.answer.Result) != `{"total": 12}` && string(a.answer.Result) != `{"total":12}` {
		t.Errorf("the caller got %+v", a)
	}
	expect(t, "a second answer", w.addon(http.MethodPost, lease, `{"ok": true}`), http.StatusNotFound, "lease_unknown")
}

// An answer the caller cannot show the admin is refused with a pointer, in the language the addon
// asks for, and the lease lives on for the right one.
func TestAddonAnswerWithoutACodeIsRefused(t *testing.T) {
	w := newV3World(t)
	w.withPages()
	p := w.polling(`{"lanes": ["interactive"], "max": 1, "wait_ms": 25000}`)
	w.served("interactive")
	asked := w.asks(inbox.Request{ID: "call_1", Lane: "interactive", Kind: "ui.rpc", Deadline: 15 * time.Second})
	items := polledItems(t, within(t, p))
	if len(items) != 1 {
		t.Fatalf("the poll got %+v", items)
	}
	lease := addonInboxPath + "/" + items[0].Lease
	got := w.addon(http.MethodPost, lease, `{"ok": false, "error": {"code": "Partner is down!", "retry": true}}`, "Accept-Language", "ru")
	expect(t, "a code no admin sees", got, http.StatusUnprocessableEntity, "problems_invalid")
	if got.value != "/error/code" || !strings.Contains(got.hint, "/error/code нарушает") {
		t.Errorf("value %q, hint %q", got.value, got.hint)
	}
	expect(t, "the right one", w.addon(http.MethodPost, lease, `{"ok": false, "error": {"code": "partner_down", "retry": true}}`), http.StatusNoContent, "")
	if a := <-asked; a.err != nil || a.answer.Error == nil || a.answer.Error.Code != "partner_down" || !a.answer.Error.Retry {
		t.Errorf("the caller got %+v", a)
	}
}

// The events of the installation come under one lease, which extends, and the ack moves the cursor
// no further than what was given (§12.3).
func TestAddonReadsItsEvents(t *testing.T) {
	w := newV3World(t)
	w.readsPayments()
	w.pay(1)
	w.pay(2)
	_, items := w.poll(`{"lanes": ["events"], "max": 100, "wait_ms": 10000}`)
	if len(items) != 2 || items[0].Kind != "event" || items[0].Lease != items[1].Lease {
		t.Fatalf("the poll got %+v", items)
	}
	last, err := strconv.ParseInt(string(items[1].ID), 10, 64)
	if err != nil {
		t.Fatalf("the id of an event is no number: %s", items[1].ID)
	}
	extended := w.addon(http.MethodPost, addonInboxPath+"/"+items[0].Lease+"/extend", `{"ms": 9223372036854775807}`)
	expect(t, "an extension past every limit", extended, http.StatusOK, "")
	var left struct {
		DeadlineMS int64 `json:"deadline_ms"`
	}
	if err := json.Unmarshal([]byte(extended.body), &left); err != nil || left.DeadlineMS < 540_000 || left.DeadlineMS > 600_000 {
		t.Errorf("extended to %s, want about the 10 minutes of the lane", extended.body)
	}
	acked := w.addon(http.MethodPost, addonInboxPath+"/ack", fmt.Sprintf(`{"lane": "events", "upto": %d, "note": "?"}`, last+100))
	expect(t, "the ack", acked, http.StatusOK, "")
	if want := fmt.Sprintf(`{"upto":%d}`, last); strings.TrimSpace(acked.body) != want {
		t.Errorf("the ack past the last event answers %s, want %s", acked.body, want)
	}
	if _, items := w.poll(`{"lanes": ["events"], "max": 100, "wait_ms": 0}`); len(items) != 0 {
		t.Errorf("after the ack the lane gives %+v", items)
	}
	expect(t, "the lease after its ack", w.addon(http.MethodPost, addonInboxPath+"/"+items[0].Lease+"/extend", `{"ms": 1000}`), http.StatusNotFound, "lease_unknown")
}

// An installation without the events lane has nothing to ack, and its cursor stands at 0.
func TestAddonAcksNothingWithoutEvents(t *testing.T) {
	w := newV3World(t)
	got := w.addon(http.MethodPost, addonInboxPath+"/ack", `{"lane": "events", "upto": 7}`)
	expect(t, "the ack", got, http.StatusOK, "")
	if strings.TrimSpace(got.body) != `{"upto":0}` {
		t.Errorf("answer %s", got.body)
	}
}

// A lane the panel does not know and one the installation was not given break no poll: with none
// left it waits out its wait and answers no items.
func TestAddonPollOfNoLaneWaitsItsWait(t *testing.T) {
	w := newV3World(t)
	for name, lanes := range map[string]string{
		"lanes of others and of nobody": `["interactive", "events", "payments", "jobs", "holograms", ""]`,
		"no lane at all":                `[]`,
	} {
		start := time.Now()
		got, items := w.poll(`{"lanes": ` + lanes + `, "max": 8, "wait_ms": 300}`)
		expect(t, name, got, http.StatusOK, "")
		if took := time.Since(start); len(items) != 0 || took < 300*time.Millisecond {
			t.Errorf("%s: %d items after %v", name, len(items), took)
		}
	}
	if w.inbox.Live(v3IID, "interactive") {
		t.Error("a poll of a lane that is not the installation's keeps it live")
	}
}

// A suspension ends the poll that waits with the refusal its token gets now, and with no item,
// though one came meanwhile (§4.9).
func TestAddonPollEndsWithASuspension(t *testing.T) {
	w := newV3World(t)
	w.withPages()
	p := w.polling(`{"lanes": ["interactive", "control"], "max": 8, "wait_ms": 25000}`)
	w.served("interactive")
	var done v3auth.Suspension
	if err := w.st.Tx(context.Background(), func(q *db.Queries) (err error) {
		done, err = w.grants.Suspend(context.Background(), q, v3IID, v3auth.SuspendAdmin, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.grants.AfterSuspend(context.Background(), v3IID, done); err != nil {
		t.Fatal(err)
	}
	expect(t, "the poll", within(t, p), http.StatusUnauthorized, "unauthorized")
	if a := <-w.asks(inbox.Request{ID: "call_1", Lane: "interactive", Kind: "ui.rpc"}); a.err == nil {
		t.Error("a suspended installation takes work")
	}
	got, _ := w.poll(`{"lanes": ["interactive"], "max": 8, "wait_ms": 0}`)
	expect(t, "the next poll", got, http.StatusUnauthorized, "unauthorized")
}

// One poll more than an installation may hold is 429 with the name of the limit, and it does not
// cost the polls that wait theirs (§12.3).
func TestAddonHoldsEightPolls(t *testing.T) {
	w := newV3World(t)
	ctx, stop := context.WithCancel(context.Background())
	var waiting sync.WaitGroup
	t.Cleanup(func() { stop(); waiting.Wait() })
	for range spec.InboxPendingPollsMax {
		waiting.Go(func() {
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, addonInboxPath+"/poll", strings.NewReader(`{"lanes": ["control"], "max": 1, "wait_ms": 25000}`))
			r.Header.Set("Authorization", bearerAccess+w.token)
			w.via(v3Peer, true).ServeHTTP(httptest.NewRecorder(), r)
		})
	}
	var got addonAnswer
	for range 200 {
		if got, _ = w.poll(`{"lanes": ["control"], "max": 1, "wait_ms": 0}`); got.status != http.StatusOK {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	expect(t, "the ninth poll", got, http.StatusTooManyRequests, "rate_limited")
	if got.value != "pending_polls" || got.retryAfter == "" {
		t.Errorf("value %q, Retry-After %q", got.value, got.retryAfter)
	}
}

// still sends the addon's request without moving the world's clock on, so that all of them are of
// one second.
func (w *v3World) still(method, path, body string, headers ...string) addonAnswer {
	addon := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = v3Peer
		w.handler.ServeHTTP(rw, r.WithContext(v3auth.WithAddonListener(r.Context())))
	})
	return call(addon, method, path, body, append([]string{"Authorization", bearerAccess + w.token}, headers...)...)
}

// slowPoll is a poll of the installation whose body has only begun (slow).
func (w *v3World) slowPoll(body string) (finish func() addonAnswer) {
	w.t.Helper()
	return w.slow(http.MethodPost, addonInboxPath+"/poll", body)
}

// slow is a request of the installation whose headers the panel has read, its token among them, and
// whose body has only begun: finish sends the rest of body and gives the answer.
func (w *v3World) slow(method, path, body string, headers ...string) (finish func() addonAnswer) {
	w.t.Helper()
	arriving, sent := io.Pipe()
	w.t.Cleanup(func() { sent.Close() })
	answered := make(chan addonAnswer, 1)
	token := bearerAccess + w.token
	go func() {
		got := send(w.via(v3Peer, true), method, path, arriving, append([]string{"Authorization", token, "Content-Type", "application/json"}, headers...)...)
		arriving.Close() // a refusal reads no body
		answered <- got
	}()
	// A write to the pipe ends once the panel reads it, which it does after it read the token.
	if _, err := io.WriteString(sent, body[:1]); err != nil {
		w.t.Fatal(path + " is over before its body")
	}
	return func() addonAnswer {
		w.t.Helper()
		if _, err := io.WriteString(sent, body[1:]); err != nil {
			w.t.Fatal(err)
		}
		sent.Close()
		return within(w.t, answered)
	}
}

// A poll goes by when its token was read, not by when its body came: rights the grant lost in
// between give it nothing.
func TestAddonPollWithALateBodyGoesByTheRightsOfNow(t *testing.T) {
	w := newV3World(t)
	w.readsPayments()
	w.pay(1)
	finish := w.slowPoll(`{"lanes": ["events"], "max": 8, "wait_ms": 0}`)
	time.Sleep(1200 * time.Millisecond) // past the second a poll may act on what was read for it
	w.grant(map[string]v3store.StoredPermission{}, nil)
	got := finish()
	expect(t, "the poll", got, http.StatusOK, "")
	if items := polledItems(t, got); len(items) != 0 {
		t.Errorf("events the addon may not read any more: %s", got.body)
	}
}

// A poll the process before began and ends after the new one took its work is refused, and takes
// nothing from the new one.
func TestAddonPollOfTheProcessBeforeWithALateBody(t *testing.T) {
	w := newV3World(t)
	w.withPages()
	finish := w.slowPoll(`{"lanes": ["interactive"], "max": 8, "wait_ms": 0}`)
	w.run(2)
	w.token = w.session(v3Peer, v3Bootstrap(2))
	p := w.polling(`{"lanes": ["interactive"], "max": 8, "wait_ms": 25000}`)
	w.served("interactive")
	asked := w.asks(inbox.Request{ID: "call_1", Lane: "interactive", Kind: "ui.rpc", Body: json.RawMessage(`{}`)})
	items := polledItems(t, within(t, p))
	if len(items) != 1 {
		t.Fatalf("the new process got %+v", items)
	}
	expect(t, "the poll of the process before", finish(), http.StatusConflict, "epoch_stale")
	expect(t, "the answer of the new one", w.addon(http.MethodPost, addonInboxPath+"/"+items[0].Lease, `{"ok": true}`), http.StatusNoContent, "")
	if a := <-asked; a.err != nil || !a.answer.OK {
		t.Errorf("the caller got %+v", a)
	}
}

// The calls of the protocol count among the installation's requests and never among its changes
// (§6.5): six answers in a second leave the five changes whole, and all of them together end at
// the twentieth request.
func TestAddonProtocolCallsAreNoMutations(t *testing.T) {
	w := newV3World(t)
	w.grant(writeUsers(1000), nil)
	user := fmt.Sprintf("/api/v1/users/%d", w.addUser("a"))
	w.clock.Add(1) // a second of its own
	sent := 0
	send := func(name, method, path, body string, status int, code string, headers ...string) addonAnswer {
		t.Helper()
		got := w.still(method, path, body, headers...)
		expect(t, name, got, status, code)
		sent++
		return got
	}
	for range 6 {
		send("an answer", http.MethodPost, addonInboxPath+"/l_"+strings.Repeat("0", 32), `{"ok": true}`, http.StatusNotFound, "lease_unknown")
	}
	for i := range 5 {
		send("a change", http.MethodPatch, user, fmt.Sprintf(`{"name": "n%d"}`, i), http.StatusOK, "", idempotencyHeader, "k"+strconv.Itoa(i))
	}
	if got := send("the sixth change", http.MethodPatch, user, `{"name": "n"}`, http.StatusTooManyRequests, "rate_limited", idempotencyHeader, "k6"); got.value != "mutations" {
		t.Errorf("the limit is %q", got.value)
	}
	sent-- // refused, it is not counted
	for sent < 20 {
		send("a poll", http.MethodPost, addonInboxPath+"/poll", `{"lanes": ["control"], "max": 1, "wait_ms": 0}`, http.StatusOK, "")
	}
	if got := send("the 21st request", http.MethodPost, addonInboxPath+"/poll", `{"lanes": ["control"], "max": 1, "wait_ms": 0}`,
		http.StatusTooManyRequests, "rate_limited"); got.value != "rps" || got.retryAfter != "1" {
		t.Errorf("the limit is %q, Retry-After %q", got.value, got.retryAfter)
	}
}

// Which calls are changes is the contract's (rate in addon_api.yaml), for the operations to come as
// for those the panel has: a POST it does not name is one, and a GET never is.
func TestAddonMutationsAreTheContracts(t *testing.T) {
	for id, rated := range map[string]bool{"poll-addon-inbox": true, "report-addon-status": true, "create-addon-session": true,
		"fetch-addon-net": true, "verify-addon-secret": true, "incr-addon-kv": false, "send-addon-alert": false} {
		mark, ok := addonauth.MarkOf(id)
		if !ok {
			t.Fatalf("the contract has no %s", id)
		}
		if got := addonMutates(&huma.Operation{OperationID: id, Method: mark.Method}); got == rated {
			t.Errorf("%s changes something: %t", id, got)
		}
	}
	for _, ops := range []map[string]bool{spec.ProtocolOps, spec.ReadOps} {
		for id := range ops {
			if addonMutates(&huma.Operation{OperationID: id, Method: http.MethodPost}) {
				t.Errorf("%s counts among the changes", id)
			}
		}
	}
	if addonMutates(&huma.Operation{OperationID: "list-users", Method: http.MethodGet}) || !addonMutates(&huma.Operation{OperationID: "create-user", Method: http.MethodPost}) {
		t.Error("a read is a change, or a change is none")
	}
}

// The bodies come from a foreign process: every field is held to its bounds, none makes a failure
// of the panel's, and the refusals come at once, whatever wait_ms says.
func TestAddonInboxBodiesAreBounded(t *testing.T) {
	w := newV3World(t)
	w.withPages()
	w.readsPayments()
	long := `"` + strings.Repeat("x", 65) + `"`
	poll, answer, extend, ack := addonInboxPath+"/poll", addonInboxPath+"/l_"+strings.Repeat("a", 32), addonInboxPath+"/l_"+strings.Repeat("a", 32)+"/extend", addonInboxPath+"/ack"
	for _, c := range []struct{ name, path, body string }{
		{"no lanes", poll, `{"max": 1, "wait_ms": 0}`},
		{"lanes that are no list", poll, `{"lanes": "control", "max": 1, "wait_ms": 0}`},
		{"lanes of numbers", poll, `{"lanes": [1], "max": 1, "wait_ms": 0}`},
		{"a lane of 65 characters", poll, `{"lanes": [` + long + `], "max": 1, "wait_ms": 0}`},
		{"65 lanes", poll, `{"lanes": [` + strings.TrimSuffix(strings.Repeat(`"control",`, 65), ",") + `], "max": 1, "wait_ms": 0}`},
		{"null for lanes", poll, `{"lanes": null, "max": 1, "wait_ms": 0}`},
		{"no max", poll, `{"lanes": ["control"], "wait_ms": 0}`},
		{"max of 0", poll, `{"lanes": ["control"], "max": 0, "wait_ms": 0}`},
		{"max of 101", poll, `{"lanes": ["control"], "max": 101, "wait_ms": 0}`},
		{"max of a half", poll, `{"lanes": ["control"], "max": 1.5, "wait_ms": 0}`},
		{"max as a text", poll, `{"lanes": ["control"], "max": "1", "wait_ms": 0}`},
		{"no wait_ms", poll, `{"lanes": ["control"], "max": 1}`},
		{"wait_ms below 0", poll, `{"lanes": ["control"], "max": 1, "wait_ms": -1}`},
		{"wait_ms of 25001", poll, `{"lanes": ["control"], "max": 1, "wait_ms": 25001}`},
		{"wait_ms past an int64", poll, `{"lanes": ["control"], "max": 1, "wait_ms": 1e30}`},
		{"a list for a poll", poll, `[]`},
		{"no body", poll, ``},
		{"no JSON", poll, `{"lanes": [`},
		{"no ok", answer, `{"result": {}}`},
		{"ok as a text", answer, `{"ok": "yes"}`},
		{"an error that is a text", answer, `{"ok": false, "error": "down"}`},
		{"a code that is a number", answer, `{"ok": false, "error": {"code": 5}}`},
		{"retry as a text", answer, `{"ok": false, "error": {"code": "down", "retry": "yes"}}`},
		{"no ms", extend, `{}`},
		{"ms of 0", extend, `{"ms": 0}`},
		{"ms below 0", extend, `{"ms": -5}`},
		{"ms of a half", extend, `{"ms": 0.5}`},
		{"ms past an int64", extend, `{"ms": 9223372036854775808}`},
		{"ms as a text", extend, `{"ms": "30000"}`},
		{"no lane to ack", ack, `{"upto": 1}`},
		{"a lane without acks", ack, `{"lane": "control", "upto": 1}`},
		{"a lane nobody knows", ack, `{"lane": "holograms", "upto": 1}`},
		{"no upto", ack, `{"lane": "events"}`},
		{"upto below 0", ack, `{"lane": "events", "upto": -1}`},
		{"upto of a half", ack, `{"lane": "events", "upto": 1.5}`},
		{"upto past an int64", ack, `{"lane": "events", "upto": 9223372036854775808}`},
		{"upto as a text", ack, `{"lane": "events", "upto": "1"}`},
	} {
		start := time.Now()
		got := w.addon(http.MethodPost, c.path, c.body)
		if got.status != http.StatusUnprocessableEntity && got.status != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want it refused", c.name, got.status, got.body)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s: refused after %v", c.name, took)
		}
	}
	expect(t, "an answer past a MiB", w.addon(http.MethodPost, answer, `{"ok": true, "pad": "`+strings.Repeat("x", addonBodyMax)+`"}`),
		http.StatusRequestEntityTooLarge, "body_too_large")
	for name, lease := range map[string]string{"of another form": "abc", "of capitals": "l_" + strings.Repeat("A", 32), "very long": "l_" + strings.Repeat("a", 4000), "of a path": "%2e%2e"} {
		expect(t, "a lease "+name, w.addon(http.MethodPost, addonInboxPath+"/"+lease, `{"ok": true}`), http.StatusNotFound, "lease_unknown")
	}
}

// The bounds the operations are described with are inbox.yaml's: huma reads them from the tags,
// which take no constant.
func TestAddonInboxKeepsToTheContract(t *testing.T) {
	body, _ := reflect.TypeFor[addonPollInput]().FieldByName("Body")
	for field, bounds := range map[string][2]int{"Max": {1, spec.InboxPollMaxItems}, "WaitMS": {0, spec.InboxPollWaitMaxMS}} {
		f, ok := body.Type.FieldByName(field)
		if !ok || f.Tag.Get("minimum") != strconv.Itoa(bounds[0]) || f.Tag.Get("maximum") != strconv.Itoa(bounds[1]) {
			t.Errorf("%s is %s, inbox.yaml has %v", field, f.Tag, bounds)
		}
	}
	var acked []string
	for name, lane := range spec.Lanes {
		if lane.Ack {
			acked = append(acked, name)
		}
	}
	ack, _ := reflect.TypeFor[addonAckInput]().FieldByName("Body")
	if lane, _ := ack.Type.FieldByName("Lane"); !slices.Equal(strings.Split(lane.Tag.Get("enum"), ","), acked) {
		t.Errorf("ack takes %s, inbox.yaml has %v", lane.Tag.Get("enum"), acked)
	}
}

// The operations of the inbox are the addon listener's, by a live session token (§5.3).
func TestAddonInboxIsTheAddonListeners(t *testing.T) {
	w := newV3World(t)
	for path, body := range map[string]string{"/poll": `{"lanes": ["control"], "max": 1, "wait_ms": 0}`, "/l_00": `{"ok": true}`, "/l_00/extend": `{"ms": 1}`,
		"/ack": `{"lane": "events", "upto": 1}`} {
		path = addonInboxPath + path
		expect(t, "the admin's session at "+path, w.admin(http.MethodPost, path, body), http.StatusUnauthorized, "wrong_listener")
		expect(t, "the token on the main listener at "+path, call(w.via(v3Peer, false), http.MethodPost, path, body, "Authorization", bearerAccess+w.token),
			http.StatusUnauthorized, "wrong_listener")
		expect(t, "no token at "+path, call(w.via(v3Peer, true), http.MethodPost, path, body), http.StatusUnauthorized, "unauthorized")
		expect(t, "the bootstrap at "+path, call(w.via(v3Peer, true), http.MethodPost, path, body, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(1)),
			http.StatusUnauthorized, "unauthorized")
	}
}
