package inbox

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

func TestLeaseIsPrefixAnd128RandomBits(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		l := newLease()
		if !strings.HasPrefix(l, spec.InboxLeasePrefix) || len(l) != len(spec.InboxLeasePrefix)+spec.InboxLeaseBits/4 || !isLease(l) {
			t.Fatalf("lease %q is not l_ and %d hex digits", l, spec.InboxLeaseBits/4)
		}
		if seen[l] {
			t.Fatalf("lease %q came twice", l)
		}
		seen[l] = true
	}
	for _, s := range []string{"", "l_", "l_" + strings.Repeat("0", 31), "l_" + strings.Repeat("0", 33),
		"l_" + strings.Repeat("A", 32), "L_" + strings.Repeat("0", 32), "x_" + strings.Repeat("0", 32),
		"l_" + strings.Repeat("0", 31) + "g", "l_" + strings.Repeat("0", 30) + "é"} {
		if isLease(s) {
			t.Errorf("%q passes as a lease", s)
		}
	}
}

func TestAnswerSkipsUnknownFields(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       Answer
	}{
		{"ok", `{"ok": true, "result": {"total": 12, "later": [1]}, "trace": "x", "error": {"code": "ignored"}}`,
			Answer{OK: true, Result: json.RawMessage(`{"total": 12, "later": [1]}`)}},
		{"failure", `{"ok": false, "error": {"code": "partner_api_down", "retry": true, "detail": "?"}, "result": {"x": 1}, "more": 1}`,
			Answer{Error: &AnswerError{Code: "partner_api_down", Retry: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, laneInteractive)
				c := h.queue(t, request("call_1", "ui.rpc", 0))
				var a Answer
				if err := json.Unmarshal([]byte(tc.body), &a); err != nil {
					t.Fatal(err)
				}
				if err := h.d.Answer(testIID, leaseOf(t, h.pollNow(t, laneInteractive)), a); err != nil {
					t.Fatal(err)
				}
				got := ended(t, c)
				if got.err != nil || !sameAnswer(got.answer, tc.want) {
					t.Fatalf("the caller got %+v, want %+v", got, tc.want)
				}
			})
		})
	}
}

// sameAnswer: a and b say the same, whatever the spacing of their results.
func sameAnswer(a, b Answer) bool {
	if a.OK != b.OK || (a.Error == nil) != (b.Error == nil) || a.Error != nil && *a.Error != *b.Error {
		return false
	}
	return compactJSON(a.Result) == compactJSON(b.Result)
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "invalid: " + string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func TestFailureWithoutACodeIsRefusedAndTheLeaseLives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		c := h.queue(t, request("call_1", "ui.rpc", 0))
		lease := leaseOf(t, h.pollNow(t, laneInteractive))
		for _, bad := range []Answer{
			{},
			{Error: &AnswerError{}},
			{Error: &AnswerError{Code: "Partner API"}},
			{Error: &AnswerError{Code: "partner_api_down\n"}},
			{Error: &AnswerError{Code: strings.Repeat("a", 65)}},
		} {
			wantProblem(t, h.d.Answer(testIID, lease, bad), addonauth.CodeProblemsInvalid, errorCodePointer)
		}
		pending(t, c)
		fixed := Answer{Error: &AnswerError{Code: "partner_api.down_2", Retry: true}}
		if err := h.d.Answer(testIID, lease, fixed); err != nil {
			t.Fatalf("the fixed answer: %v", err)
		}
		if got := ended(t, c); got.err != nil || got.answer.OK || *got.answer.Error != *fixed.Error {
			t.Fatalf("the caller got %+v, want the failure", got)
		}
	})
}

func TestCheckRefusesAnAnswerAndTheLeaseLives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		r := request("cfg_1", "configure", 30*time.Second)
		r.Check = func(a Answer) error {
			if string(a.Result) == `{"ok":false,"problems":[{"code":"Too Big"}]}` {
				return refuse(addonauth.CodeProblemsInvalid, "/result/problems/0/code")
			}
			return nil
		}
		c := h.queue(t, r)
		lease := leaseOf(t, h.pollNow(t, laneControl))
		err := h.d.Answer(testIID, lease, Answer{OK: true, Result: json.RawMessage(`{"ok":false,"problems":[{"code":"Too Big"}]}`)})
		wantProblem(t, err, addonauth.CodeProblemsInvalid, "/result/problems/0/code")
		pending(t, c)
		h.answer(t, lease, `{"ok":false,"problems":[{"code":"too_big"}]}`)
		if got := ended(t, c); got.err != nil || string(got.answer.Result) != `{"ok":false,"problems":[{"code":"too_big"}]}` {
			t.Fatalf("the caller got %+v, want the fixed answer", got)
		}
	})
}

func TestLateTimerOfAMovedDeadlineIsIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.clock.stopLate()
		h.pollNow(t, laneControl)
		c := h.queue(t, request("mig_1", "lifecycle.migrate", 0))
		lease := leaseOf(t, h.pollNow(t, laneControl))
		if _, err := h.d.Extend(t.Context(), h.g, lease, 2*time.Minute); err != nil {
			t.Fatal(err)
		}
		h.clock.Advance(time.Minute) // the first deadline's timer runs all the same
		pending(t, c)
		h.answer(t, lease, `{}`)
		h.clock.Advance(time.Minute) // and the second's, after the answer
		if got := ended(t, c); got.err != nil {
			t.Fatalf("call: %v, want the answer", got.err)
		}
	})
}

func TestRequestIsCheckedAndBounded(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    Request
		want time.Duration
	}{
		{"the kind's default", request("a", "ui.rpc", 0), 10 * time.Second},
		{"over the kind's bounds", request("a", "ui.rpc", time.Minute), 15 * time.Second},
		{"under them", request("a", "ui.rpc", time.Millisecond), 300 * time.Millisecond},
		{"the lane's bounds", request("a", "payment.webhook", time.Minute), 40 * time.Second},
		{"the kind's own over the lane's", request("a", "lifecycle.migrate", 0), time.Minute},
	} {
		got, err := tc.r.prepared()
		if err != nil || got.Deadline != tc.want {
			t.Errorf("%s: %v %v, want %v", tc.name, got.Deadline, err, tc.want)
		}
	}
	empty, err := Request{ID: "a", Lane: laneControl, Kind: "check", Deadline: 10 * time.Second}.prepared()
	if err != nil || string(empty.Body) != "{}" {
		t.Errorf("no body: %q %v, want {}", empty.Body, err)
	}
	for name, r := range map[string]Request{
		"no deadline and no default": request("a", "configure", 0),
		"a lane of the database":     {ID: "a", Lane: laneEvents, Kind: "event", Deadline: time.Second},
		"a kind of another lane":     {ID: "a", Lane: laneInteractive, Kind: "configure", Deadline: time.Second},
		"an unknown kind":            {ID: "a", Lane: laneInteractive, Kind: "x.new", Deadline: time.Second},
		"no id":                      request("", "ui.rpc", 0),
		"a body that is not JSON":    {ID: "a", Lane: laneInteractive, Kind: "ui.rpc", Body: json.RawMessage(`{`)},
		"a ctx that is not JSON":     {ID: "a", Lane: laneInteractive, Kind: "ui.rpc", Ctx: json.RawMessage(`nope`)},
	} {
		if _, err := r.prepared(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestMalformedRequestFailsTheCallerAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		_, err := h.d.Call(t.Context(), testIID, request("cfg_1", "configure", 0))
		if err == nil || errors.Is(err, ErrUnavailable) {
			t.Fatalf("got %v, want the request's own error", err)
		}
	})
}

func TestItemIDIsANumberOfTheFeedOrAString(t *testing.T) {
	b, err := json.Marshal([]Item{
		{ID: FeedID(81234), Lease: "l_c41e", Lane: laneEvents, Kind: "event", DeadlineMS: 60000, Body: json.RawMessage(`{}`)},
		{ID: TextID("upd_77812"), Lease: "l_9a3f", Lane: laneInteractive, Kind: "ui.rpc", DeadlineMS: 10000,
			Ctx: json.RawMessage(`{"page":"settings"}`), Body: json.RawMessage(`{}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":81234,"lease":"l_c41e","lane":"events","kind":"event","deadline_ms":60000,"body":{}},` +
		`{"id":"upd_77812","lease":"l_9a3f","lane":"interactive","kind":"ui.rpc","deadline_ms":10000,"ctx":{"page":"settings"},"body":{}}]`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	if FeedID(81234).String() != "81234" || TextID("upd_77812").String() != "upd_77812" {
		t.Error("String is not the id as text")
	}
}

// An item is used as many times as its limit says, while the installation it was handed to has it in
// hand: not before a poll has taken it, not by another name, kind or installation, not once it is over.
func TestAnItemIsUsedWhileItIsInHand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		use := func(iid, id, kind string) bool { return h.d.UseItem(iid, id, kind, 2) }
		const kind = "payment.webhook"
		h.pollNow(t, lanePayments)
		h.queue(t, request("pay_1", kind, 10*time.Second))
		if use(testIID, "pay_1", kind) {
			t.Error("an item no poll has taken is used")
		}
		lease := leaseOf(t, h.pollNow(t, lanePayments))
		if use(otherIID, "pay_1", kind) || use(testIID, "pay_2", kind) || use(testIID, "pay_1", "payment.status") {
			t.Error("another installation, id or kind uses the item")
		}
		used := 0
		for range 3 {
			if use(testIID, "pay_1", kind) {
				used++
			}
		}
		if used != 2 {
			t.Errorf("the item is used %d times, want twice and no more", used)
		}
		h.answer(t, lease, `{}`)

		h.queue(t, request("pay_2", kind, 10*time.Second))
		h.answer(t, leaseOf(t, h.pollNow(t, lanePayments)), `{}`)
		h.queue(t, request("pay_3", kind, 10*time.Second))
		h.pollNow(t, lanePayments)
		h.clock.Advance(10 * time.Second)
		if use(testIID, "pay_2", kind) || use(testIID, "pay_3", kind) {
			t.Error("an item answered or past its deadline is used")
		}
	})
}
