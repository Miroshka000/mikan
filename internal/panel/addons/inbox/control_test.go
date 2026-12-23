package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// runtimeRow is what the database has of one installation for the control lane, as
// v3store.Runtimes works it out: the revs of its grant and settings, the versions of its data and
// of the build that runs.
type runtimeRow struct {
	grantRev, grantSeen int64
	settingsRev         int64 // due, 0 for none
	dataOf, runs        string
	failures            int
	code                string
	checks              []v3auth.CheckOutcome
}

// fakeRuntimes is the ControlStore of the tests, shared by the runs of a panel that starts anew.
type fakeRuntimes struct {
	mu   sync.Mutex
	rows map[string]*runtimeRow
	// looks counts the reads of what is due.
	looks int
	// failReads and failWrites are the errors of a database that is down.
	failReads, failWrites error
	// onWrite runs as a write starts, with its context.
	onWrite func(ctx context.Context)
}

func (f *fakeRuntimes) change(iid string, fn func(*runtimeRow)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]*runtimeRow{}
	}
	if f.rows[iid] == nil {
		f.rows[iid] = &runtimeRow{}
	}
	fn(f.rows[iid])
}

func (f *fakeRuntimes) row(iid string) runtimeRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.rows[iid]
}

func (f *fakeRuntimes) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.looks
}

func (f *fakeRuntimes) fail(reads, writes error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failReads, f.failWrites = reads, writes
}

// approvedAt is when the build the test's installations run was approved.
var approvedAt = time.Unix(1_797_000_000, 0)

func (f *fakeRuntimes) ControlDue(_ context.Context, iids []string) ([]v3auth.ControlDue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.looks++
	if f.failReads != nil {
		return nil, f.failReads
	}
	var due []v3auth.ControlDue
	for _, iid := range iids {
		r := f.rows[iid]
		if r == nil {
			continue
		}
		d := v3auth.ControlDue{IID: iid, SettingsRev: r.settingsRev, MigrateTo: r.runs, ApprovedAt: approvedAt}
		if r.grantRev > r.grantSeen {
			d.GrantRev = r.grantRev
		}
		if r.dataOf != r.runs && r.failures < v3auth.MigrateFailuresMax {
			d.MigrateFrom = r.dataOf
		}
		if d.GrantRev > 0 || d.SettingsRev > 0 || d.MigrateFrom != "" {
			due = append(due, d)
		}
	}
	return due, nil
}

func (f *fakeRuntimes) write(ctx context.Context, iid string, fn func(*runtimeRow)) error {
	f.mu.Lock()
	hook := f.onWrite
	f.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
	// A write with an ended context fails, as one of the database does.
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWrites != nil {
		return f.failWrites
	}
	fn(f.rows[iid])
	return nil
}

func (f *fakeRuntimes) hook(fn func(ctx context.Context)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onWrite = fn
}

func (f *fakeRuntimes) GrantSeen(ctx context.Context, iid string, rev int64) error {
	return f.write(ctx, iid, func(r *runtimeRow) { r.grantSeen = max(r.grantSeen, rev) })
}

func (f *fakeRuntimes) SettingsSeen(ctx context.Context, iid string, rev int64) error {
	return f.write(ctx, iid, func(r *runtimeRow) {
		if r.settingsRev == rev {
			r.settingsRev = 0
		}
	})
}

func (f *fakeRuntimes) Migrated(ctx context.Context, iid, from, to string) error {
	return f.write(ctx, iid, func(r *runtimeRow) {
		if r.dataOf == from {
			r.dataOf, r.failures, r.code = to, 0, ""
		}
	})
}

func (f *fakeRuntimes) MigrationFailed(ctx context.Context, m v3auth.MigrationFailure) (int, error) {
	var failures int
	err := f.write(ctx, m.IID, func(r *runtimeRow) {
		if r.dataOf != m.From || r.runs != m.To {
			return
		}
		r.failures++
		if m.Final {
			r.failures = v3auth.MigrateFailuresMax
		}
		r.code, failures = m.Code, r.failures
	})
	return failures, err
}

func (f *fakeRuntimes) SaveCheck(ctx context.Context, iid string, c v3auth.CheckOutcome) error {
	return f.write(ctx, iid, func(r *runtimeRow) { r.checks = append(r.checks, c) })
}

// controlHarness is a harness with the control lane of its dispatcher over a store the test
// changes.
type controlHarness struct {
	*harness
	store *fakeRuntimes
	c     *Control
}

func newControlHarness(t *testing.T) *controlHarness {
	h := newHarness(t)
	store := &fakeRuntimes{}
	store.change(testIID, func(r *runtimeRow) { *r = runtimeRow{grantRev: 7, grantSeen: 7, dataOf: "1.4.0", runs: "1.4.0"} })
	return &controlHarness{harness: h, store: store, c: NewControl(h.d, store, h.clock, slog.New(slog.NewTextHandler(io.Discard, nil)))}
}

// result is what a call of Control ended in.
type result[T any] struct {
	value T
	err   error
}

// started runs fn in its own goroutine.
func started[T any](fn func() (T, error)) <-chan result[T] {
	out := make(chan result[T], 1)
	go func() {
		v, err := fn()
		out <- result[T]{v, err}
	}()
	return out
}

// configure offers p to the test's addon, whose control lane is live.
func (h *controlHarness) configure(t *testing.T, p Proposal) <-chan result[Verdict] {
	t.Helper()
	h.pollNow(t, laneControl)
	return started(func() (Verdict, error) { return h.c.Configure(t.Context(), testIID, p) })
}

// one is the only item of a poll of the control lane, failing the test when there is not one.
func (h *controlHarness) one(t *testing.T) Item {
	t.Helper()
	synctest.Wait()
	items := h.pollNow(t, laneControl)
	leaseOf(t, items)
	return items[0]
}

// none fails the test when a poll of the control lane gets an item.
func (h *controlHarness) none(t *testing.T) {
	t.Helper()
	synctest.Wait()
	if items := h.pollNow(t, laneControl); len(items) != 0 {
		t.Fatalf("got %+v, want nothing", items)
	}
}

func TestConfigureOffersTheValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    Proposal
		body string
	}{
		{"values and secrets", Proposal{ItemID: "item_draft", Values: map[string]any{"bonus_days": json.Number("7")}, SecretsSet: []string{"partner_token"}},
			`{"settings":{"bonus_days":7},"secrets_set":["partner_token"]}`},
		{"a form left empty", Proposal{}, `{"settings":{},"secrets_set":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newControlHarness(t)
				c := h.configure(t, tc.p)
				it := h.one(t)
				if it.Kind != "configure" || it.Lane != laneControl || it.DeadlineMS != 30000 || string(it.Body) != tc.body {
					t.Fatalf("item %+v with the body %s, want configure for 30 s with %s", it, it.Body, tc.body)
				}
				if tc.p.ItemID != "" && it.ID.String() != tc.p.ItemID {
					t.Fatalf("id %s, want the proposal's %s", it.ID, tc.p.ItemID)
				}
				h.answer(t, it.Lease, `{"ok":true}`)
				if got := ended(t, c); got.err != nil || !got.value.OK || got.value.Problems != nil {
					t.Fatalf("configure ended in %+v", got)
				}
			})
		})
	}
}

// Two items of calls of their own never have one id: relay builds idempotency keys from it.
func TestItemIDsDiffer(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := NewItemID()
		if seen[id] || !strings.HasPrefix(id, "item_") || len(id) != len("item_")+32 {
			t.Fatalf("id %q", id)
		}
		seen[id] = true
	}
}

// How a configure ends besides a verdict (§12.5): the addon said nothing of the values in every
// case but the end of the admin's request, so the panel saves them unchecked.
func TestConfigureWithoutAVerdict(t *testing.T) {
	for _, tc := range []struct {
		name      string
		run       func(t *testing.T, h *controlHarness) <-chan result[Verdict]
		want      error
		unchecked bool
	}{
		{"no poll of the lane", func(t *testing.T, h *controlHarness) <-chan result[Verdict] {
			h.pollNow(t, laneInteractive)
			return started(func() (Verdict, error) { return h.c.Configure(t.Context(), testIID, Proposal{}) })
		}, ErrUnavailable, true},
		{"no poll comes for the item", func(t *testing.T, h *controlHarness) <-chan result[Verdict] {
			c := h.configure(t, Proposal{})
			pending(t, c)
			h.clock.Advance(adminDeadline)
			return c
		}, ErrUnavailable, true},
		{"no answer by the deadline", func(t *testing.T, h *controlHarness) <-chan result[Verdict] {
			c := h.configure(t, Proposal{})
			h.one(t)
			h.clock.Advance(adminDeadline - time.Millisecond)
			pending(t, c)
			h.clock.Advance(time.Millisecond)
			return c
		}, ErrTimeout, true},
		{"the item failed", func(t *testing.T, h *controlHarness) <-chan result[Verdict] {
			c := h.configure(t, Proposal{})
			lease := h.one(t).Lease
			if err := h.d.Answer(testIID, lease, Answer{Error: &AnswerError{Code: "bad_body", Retry: true}}); err != nil {
				t.Fatal(err)
			}
			return c
		}, &AnswerError{Code: "bad_body", Retry: true}, true},
		{"the access revoked", func(t *testing.T, h *controlHarness) <-chan result[Verdict] {
			c := h.configure(t, Proposal{})
			h.one(t)
			h.d.Revoke(testIID)
			return c
		}, ErrUnavailable, true},
		{"the admin left", func(t *testing.T, h *controlHarness) <-chan result[Verdict] {
			ctx, leave := context.WithCancel(t.Context())
			h.pollNow(t, laneControl)
			c := started(func() (Verdict, error) { return h.c.Configure(ctx, testIID, Proposal{}) })
			pending(t, c)
			leave()
			return c
		}, context.Canceled, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newControlHarness(t)
				got := ended(t, tc.run(t, h))
				var failed, want *AnswerError
				same := errors.Is(got.err, tc.want)
				if errors.As(tc.want, &want) {
					same = errors.As(got.err, &failed) && failed.Code == want.Code && failed.Retry == want.Retry
				}
				if !same || got.value.OK || Unchecked(got.err) != tc.unchecked {
					t.Fatalf("ended in %+v, %v (unchecked %t), want %v (unchecked %t)", got.value, got.err, Unchecked(got.err), tc.want, tc.unchecked)
				}
			})
		})
	}
}

// problemList is a JSON list of n problems of the form.
func problemList(n int) string {
	return "[" + strings.TrimSuffix(strings.Repeat(`{"code":"bad"},`, n), ",") + "]"
}

func TestConfigureTakesProblems(t *testing.T) {
	long := strings.Repeat("я", spec.InboxMessageMax)
	for _, tc := range []struct {
		name, result string
		want         []v3auth.AddonProblem
	}{
		{"by field", `{"ok":false,"problems":[{"field":"bonus_days","code":"too_big","message":{"ru":"Не больше 30","en":"At most 30"}}]}`,
			[]v3auth.AddonProblem{{Field: "bonus_days", Code: "too_big", Message: map[string]string{"ru": "Не больше 30", "en": "At most 30"}}}},
		{"none given", `{"ok":false}`, []v3auth.AddonProblem{}},
		{"of the form as a whole", `{"ok":false,"problems":[{"code":"a.b_9"},{"field":null,"code":"x","message":null}]}`,
			[]v3auth.AddonProblem{{Code: "a.b_9", Message: map[string]string{}}, {Code: "x", Message: map[string]string{}}}},
		{"fields a later minor has", `{"ok":false,"later":1,"problems":[{"field":"a","code":"x","message":{"ru":"т"},"hint":{"deep":[1]}}]}`,
			[]v3auth.AddonProblem{{Field: "a", Code: "x", Message: map[string]string{"ru": "т"}}}},
		{"a name no field has", `{"ok":false,"problems":[{"field":"menu_hosts/2","code":"x"},{"field":"` + strings.Repeat("a", 65) + `","code":"y"}]}`,
			[]v3auth.AddonProblem{{Code: "x", Message: map[string]string{}}, {Code: "y", Message: map[string]string{}}}},
		{"control and bidi characters", `{"ok":false,"problems":[{"code":"x","message":{"ru":"a\u202eb\u0000c\nd\t e","en":"\u2066\u200b"}}]}`,
			[]v3auth.AddonProblem{{Code: "x", Message: map[string]string{"ru": "abc d e"}}}},
		{"markup is text", `{"ok":false,"problems":[{"code":"x","message":{"en":"<b onclick=1>hi</b>"}}]}`,
			[]v3auth.AddonProblem{{Code: "x", Message: map[string]string{"en": "<b onclick=1>hi</b>"}}}},
		{"a language the admin has not", `{"ok":false,"problems":[{"code":"x","message":{"de":"` + strings.Repeat("ä", 600) + `","en":"Too big"}}]}`,
			[]v3auth.AddonProblem{{Code: "x", Message: map[string]string{"en": "Too big"}}}},
		{"a message as long as may be", `{"ok":false,"problems":[{"code":"x","message":{"ru":"` + long + `"}}]}`,
			[]v3auth.AddonProblem{{Code: "x", Message: map[string]string{"ru": long}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newControlHarness(t)
				c := h.configure(t, Proposal{})
				h.answer(t, h.one(t).Lease, tc.result)
				if got := ended(t, c); got.err != nil || got.value.OK || !reflect.DeepEqual(got.value.Problems, tc.want) {
					t.Fatalf("got %+v, want the problems %+v", got, tc.want)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		c := h.configure(t, Proposal{})
		h.answer(t, h.one(t).Lease, `{"ok":false,"problems":`+problemList(spec.InboxProblemsMax)+`}`)
		if got := ended(t, c); got.err != nil || len(got.value.Problems) != spec.InboxProblemsMax {
			t.Fatalf("%d problems, %v", len(got.value.Problems), got.err)
		}
	})
}

// An answer over the limits of inbox.yaml problems, or of another form, is not taken: 422
// problems_invalid with a pointer to what is wrong. The lease lives on, so the right answer still
// reaches the admin.
func TestConfigureRefusesABadAnswer(t *testing.T) {
	problem := func(p string) string { return `{"ok":false,"problems":[{"code":"fine"},` + p + `]}` }
	for _, tc := range []struct{ name, result, pointer string }{
		{"no result", ``, "/result/ok"},
		{"a result of nothing", `null`, "/result/ok"},
		{"a result that is no object", `[true]`, "/result"},
		{"no verdict", `{"problems":[]}`, "/result/ok"},
		{"a verdict in words", `{"ok":"yes"}`, "/result/ok"},
		{"problems that are no list", `{"ok":false,"problems":{"field":"a"}}`, "/result/problems"},
		{"a problem more than may be", `{"ok":false,"problems":` + problemList(spec.InboxProblemsMax+1) + `}`, "/result/problems"},
		{"a problem that is no object", problem(`"bad"`), "/result/problems/1"},
		{"a field that is no name", problem(`{"field":7,"code":"x"}`), "/result/problems/1/field"},
		{"a problem without a code", problem(`{"field":"a"}`), "/result/problems/1/code"},
		{"a code in upper case", problem(`{"code":"TooBig"}`), "/result/problems/1/code"},
		{"a code a character too long", problem(`{"code":"` + strings.Repeat("a", 65) + `"}`), "/result/problems/1/code"},
		{"a code with a line after it", problem(`{"code":"a\nb"}`), "/result/problems/1/code"},
		{"a message without a language", problem(`{"code":"x","message":"Too big"}`), "/result/problems/1/message"},
		{"a message a character too long", problem(`{"code":"x","message":{"en":"` + strings.Repeat("x", spec.InboxMessageMax+1) + `"}}`),
			"/result/problems/1/message/en"},
		{"problems over the limits beside values that fit", `{"ok":true,"problems":[{"code":"?"}]}`, "/result/problems/0/code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newControlHarness(t)
				c := h.configure(t, Proposal{})
				lease := h.one(t).Lease
				err := h.d.Answer(testIID, lease, Answer{OK: true, Result: json.RawMessage(tc.result)})
				wantProblem(t, err, addonauth.CodeProblemsInvalid, tc.pointer)
				pending(t, c)
				h.answer(t, lease, `{"ok":true}`)
				if got := ended(t, c); got.err != nil || !got.value.OK {
					t.Fatalf("after the right answer %+v", got)
				}
			})
		})
	}
}

// The outcome of a check stays for the admin's card; a check the addon did not make leaves the
// one before.
func TestCheckKeepsItsOutcome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		check := func() <-chan result[v3auth.CheckOutcome] {
			h.pollNow(t, laneControl)
			return started(func() (v3auth.CheckOutcome, error) { return h.c.Check(t.Context(), testIID) })
		}
		c := check()
		it := h.one(t)
		if it.Kind != "check" || it.DeadlineMS != 30000 || string(it.Body) != `{}` {
			t.Fatalf("item %+v with the body %s", it, it.Body)
		}
		wantProblem(t, h.d.Answer(testIID, it.Lease, Answer{OK: true, Result: json.RawMessage(`{"status":"good"}`)}),
			addonauth.CodeProblemsInvalid, "/result/status")
		wantProblem(t, h.d.Answer(testIID, it.Lease, Answer{OK: true, Result: json.RawMessage(`{"status":"warn","problems":[{}]}`)}),
			addonauth.CodeProblemsInvalid, "/result/problems/0/code")
		h.clock.Advance(2 * time.Second)
		h.answer(t, it.Lease, `{"status":"warn","problems":[{"code":"partner_api_slow"}]}`)
		want := v3auth.CheckOutcome{Status: v3auth.CheckWarn, At: h.clock.Now(),
			Problems: []v3auth.AddonProblem{{Code: "partner_api_slow", Message: map[string]string{}}}}
		if got := ended(t, c); got.err != nil || !reflect.DeepEqual(got.value, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}

		c = check()
		h.one(t)
		h.clock.Advance(adminDeadline)
		if got := ended(t, c); !errors.Is(got.err, ErrTimeout) {
			t.Fatalf("a check without an answer: %+v", got)
		}
		if kept := h.store.row(testIID).checks; !reflect.DeepEqual(kept, []v3auth.CheckOutcome{want}) {
			t.Fatalf("kept %+v, want the first outcome alone", kept)
		}

		down := errors.New("the database is down")
		h.store.fail(nil, down)
		c = check()
		h.answer(t, h.one(t).Lease, `{"status":"ok"}`)
		if got := ended(t, c); !errors.Is(got.err, down) {
			t.Fatalf("a check that was not kept: %+v", got)
		}
	})
}

func TestStopAsksTheAddon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		stop := func(reason StopReason) <-chan result[struct{}] {
			h.pollNow(t, laneControl)
			return started(func() (struct{}, error) { return struct{}{}, h.c.Stop(t.Context(), testIID, reason) })
		}
		s := stop(StopRemove)
		it := h.one(t)
		if it.Kind != "stop" || it.DeadlineMS != 10000 || string(it.Body) != `{"reason":"remove"}` {
			t.Fatalf("item %+v with the body %s", it, it.Body)
		}
		h.answer(t, it.Lease, ``) // {ok: true} with no result, as an SDK that has nothing to say
		if got := ended(t, s); got.err != nil {
			t.Fatal(got.err)
		}
		s = stop(StopAdmin)
		h.one(t)
		h.clock.Advance(stopDeadline)
		if got := ended(t, s); !errors.Is(got.err, ErrTimeout) {
			t.Fatalf("a stop the addon did not answer: %v", got.err)
		}
	})
}

// What an addon reports of itself is held to the rules of the problems, by its pointer in the
// body of the report.
func TestReportOfAnAddon(t *testing.T) {
	now := time.Unix(1_797_000_100, 0)
	for _, tc := range []struct {
		name, status, code string
		message            map[string]string
		want               v3auth.AddonReport
		pointer            string
	}{
		{"a trouble", "degraded", "partner_api_down", map[string]string{"ru": "Партнёр\u202e не отвечает", "fr": "…"},
			v3auth.AddonReport{Status: v3auth.ReportDegraded, Code: "partner_api_down", Message: map[string]string{"ru": "Партнёр не отвечает"}, At: now}, ""},
		{"well", "ok", "", nil, v3auth.AddonReport{Status: v3auth.ReportOK, Message: map[string]string{}, At: now}, ""},
		{"well, by a code", "ok", "recovered", nil, v3auth.AddonReport{Status: v3auth.ReportOK, Code: "recovered", Message: map[string]string{}, At: now}, ""},
		{"no status", "", "x", nil, v3auth.AddonReport{}, "/status"},
		{"a status of the panel's", "suspended", "x", nil, v3auth.AddonReport{}, "/status"},
		{"a trouble without a code", "degraded", "", nil, v3auth.AddonReport{}, "/code"},
		{"a code of another form", "ok", "Re covered", nil, v3auth.AddonReport{}, "/code"},
		{"a long message", "degraded", "x", map[string]string{"ru": strings.Repeat("ы", spec.InboxMessageMax+1)}, v3auth.AddonReport{}, "/message/ru"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReportOf(tc.status, tc.code, tc.message, now)
			if tc.pointer != "" {
				wantProblem(t, err, addonauth.CodeProblemsInvalid, tc.pointer)
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

// An item that yields leaves a full queue to one that does not, and only then.
func TestItemThatYieldsGivesItsPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		yielding := request("news", "grant.changed", 10*time.Second)
		yielding.Yields = true
		first := h.queue(t, yielding)
		if got := ended(t, h.call(t.Context(), yielding)); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("a second one that yields: %v, want it refused as the queue is full", got.err)
		}
		pending(t, first)
		admins := h.queue(t, request("cfg", "configure", 10*time.Second))
		if got := ended(t, first); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("the item that yields: %v, want ErrUnavailable", got.err)
		}
		if got := ended(t, h.call(t.Context(), request("chk", "check", 10*time.Second))); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("an item in the place of an admin's: %v", got.err)
		}
		items := h.pollNow(t, laneControl)
		h.answer(t, leaseOf(t, items), `{}`)
		if got := ended(t, admins); got.err != nil || items[0].ID.String() != "cfg" {
			t.Fatalf("got %s, %v, want the admin's", items[0].ID, got.err)
		}

		// One the addon has in hand yields to nobody.
		taken := h.queue(t, yielding)
		lease := leaseOf(t, h.pollNow(t, laneControl))
		h.queue(t, request("cfg2", "configure", 10*time.Second))
		pending(t, taken)
		h.answer(t, lease, `{}`)
		if got := ended(t, taken); got.err != nil {
			t.Fatal(got.err)
		}
	})
}

func TestLiveInstallationsOfALane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		if live := h.d.LiveOn(laneControl); len(live) != 0 {
			t.Fatalf("before any poll %v", live)
		}
		h.pollNowAs(t, grantee(otherIID, allLanes...), laneInteractive)
		h.pollNow(t, laneControl)
		if live := h.d.LiveOn(laneControl); !slices.Equal(live, []string{testIID}) {
			t.Fatalf("live on control %v, want %s", live, testIID)
		}
		h.clock.Advance(liveWindow)
		if live := h.d.LiveOn(laneControl); len(live) != 0 {
			t.Fatalf("5 seconds after the last poll %v", live)
		}
	})
}

// String names a try in a failed test.
func (r runtimeRow) String() string {
	return fmt.Sprintf("grant %d seen %d, settings %d, data of %s on %s, %d failures %q", r.grantRev, r.grantSeen, r.settingsRev, r.dataOf, r.runs, r.failures, r.code)
}
