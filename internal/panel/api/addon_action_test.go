package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// changeWorld is addonWorld over PostgreSQL: the handlers of update-user (a unit of
// changes_per_day a call) and extend-user (a budget of its body) do what a test says, and what the
// middleware writes with them is in the database. The worlds of one test share a store, each empty.
type changeWorld struct {
	*addonWorld
	t       *testing.T
	st      *store.Store
	folders int // the names given so far: no two folders share one
}

func changeStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func newChangeWorld(t *testing.T, st *store.Store) *changeWorld {
	t.Helper()
	w := &changeWorld{addonWorld: newAddonWorld(t), t: t, st: st}
	for _, query := range []string{
		`DELETE FROM addon_installs`, `DELETE FROM user_folders`, `DELETE FROM audit_log`,
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'), 'hex'), '{}', 'local/bot', '1.0.0', 1) ON CONFLICT DO NOTHING`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT 'inst1', ref, 'local', 3, version, 'sha256:build', sha256, 'local', 'running', 1, 1 FROM addon_manifests`,
	} {
		if _, err := st.DB.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	w.h.d.Store = st
	w.gate.Tx, w.gate.Idempotency, w.gate.Budgets = st.Tx, v3store.NewIdempotency(st.Q), v3store.Budgets{}
	w.gate.Access, w.gate.Journal = v3store.NewObjectAccess(st.Q), audit.Journal{}
	return w
}

// change is what a handler does: it makes a folder, and tells of it in the transaction.
func (w *changeWorld) change(ctx context.Context, tell ...func(ctx context.Context)) error {
	return w.st.Tx(ctx, func(q *db.Queries) error {
		for _, f := range tell {
			f(ctx)
		}
		_, err := q.CreateFolder(ctx, db.CreateFolderParams{Name: w.folder()})
		return err
	})
}

func (w *changeWorld) count(query string, args ...any) int64 {
	w.t.Helper()
	var n int64
	if err := w.st.DB.QueryRow(query, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (w *changeWorld) folder() string {
	w.folders++
	return "folder " + strconv.Itoa(w.folders)
}

// changed is how many changes the handlers made.
func (w *changeWorld) changed() int64 { return w.count(`SELECT count(*) FROM user_folders`) }

// used is what the installation has spent of budget.
func (w *changeWorld) used(budget string) int64 {
	return w.count(`SELECT coalesce(sum(used), 0) FROM addon_budget_use WHERE budget = $1`, budget)
}

func (w *changeWorld) lines(action string) int64 {
	return w.count(`SELECT count(*) FROM audit_log WHERE action = $1`, action)
}

// update calls update-user under key; a panic of the handler is what the server makes of it, a
// closed connection.
func (w *changeWorld) update(key string) (got addonAnswer) {
	defer func() {
		if recover() != nil {
			got = addonAnswer{status: panicked}
		}
	}()
	return call(w.addon, http.MethodPatch, "/api/v1/users/7", `{"name":"a"}`, "Authorization", bearerAccess+testAccess, idempotencyHeader, key)
}

func (w *changeWorld) extend(key string) addonAnswer {
	return call(w.addon, http.MethodPost, "/api/v1/users/7/extend", "", "Authorization", bearerAccess+testAccess, idempotencyHeader, key)
}

const panicked = -1

// deafKeys keeps no answer: the database is gone once the action is done.
type deafKeys struct{ v3auth.IdempotencyStore }

func (deafKeys) Finish(context.Context, *db.Queries, string, string, int, []byte) error {
	return errors.New("gone")
}

// What became of the action decides what its key, its units and the journal are, whatever its
// handler answers: an action that committed is never run again by its key, one that did not
// leaves the key and the units free (§4.6, §6.7).
func TestAddonActionKeepsItsKey(t *testing.T) {
	st := changeStore(t)
	for _, c := range []struct {
		name   string
		do     func(w *changeWorld, ctx context.Context) error
		keys   func(v3auth.IdempotencyStore) v3auth.IdempotencyStore
		first  int
		again  int    // the same key once more
		detail string // of the second answer
		// After both calls: the changes made and the units spent.
		changed, used int64
	}{
		{name: "done", do: func(w *changeWorld, ctx context.Context) error { return w.change(ctx) },
			first: 200, again: 200, changed: 1, used: 1},
		{name: "done, the answer not kept", do: func(w *changeWorld, ctx context.Context) error { return w.change(ctx) },
			keys:  func(k v3auth.IdempotencyStore) v3auth.IdempotencyStore { return deafKeys{k} },
			first: 200, again: 409, detail: "idempotency_answer_lost", changed: 1, used: 1},
		{name: "done, then a panic", do: func(w *changeWorld, ctx context.Context) error {
			if err := w.change(ctx); err != nil {
				return err
			}
			panic("after the commit")
		}, first: panicked, again: 409, detail: "idempotency_answer_lost", changed: 1, used: 1},
		{name: "done, then refused", do: func(w *changeWorld, ctx context.Context) error {
			return errors.Join(w.change(ctx), huma.Error409Conflict("later"))
		}, first: 409, again: 409, detail: "idempotency_answer_lost", changed: 1, used: 1},
		{name: "done and taken back", do: func(w *changeWorld, ctx context.Context) error {
			err := w.change(ctx)
			action.Undone(ctx)
			return errors.Join(err, huma.Error502BadGateway("provider"))
		}, first: 502, again: 502, detail: "provider", changed: 2},
		{name: "done, something else taken back on the way", do: func(w *changeWorld, ctx context.Context) error {
			action.Undone(ctx)
			return w.change(ctx)
		}, first: 200, again: 200, changed: 1, used: 1},
		{name: "refused", do: func(*changeWorld, context.Context) error { return huma.Error409Conflict("no") },
			first: 409, again: 409, detail: "no"},
		{name: "rolled back", do: func(w *changeWorld, ctx context.Context) error {
			return w.st.Tx(ctx, func(q *db.Queries) error {
				_, err := q.CreateFolder(ctx, db.CreateFolderParams{Name: w.folder()})
				return errors.Join(err, huma.Error422UnprocessableEntity("bad"))
			})
		}, first: 422, again: 422, detail: "bad"},
		{name: "failed", do: func(*changeWorld, context.Context) error { return errors.New("broken") },
			first: 500, again: 500, detail: "unexpected error occurred", used: 2},
		{name: "nothing in the database to change", do: func(*changeWorld, context.Context) error { return nil },
			first: 200, again: 200, used: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newChangeWorld(t, st)
			if c.keys != nil {
				w.gate.Idempotency = c.keys(w.gate.Idempotency)
			}
			w.updateUser = func(ctx context.Context) error { return c.do(w, ctx) }
			first := w.update("k")
			if first.status != c.first {
				t.Fatalf("first: %d %s, want %d", first.status, first.body, c.first)
			}
			again := w.update("k")
			expect(t, "again", again, c.again, c.detail)
			if c.again == http.StatusOK && again.body != first.body {
				t.Errorf("again: %s, want the first answer %s", again.body, first.body)
			}
			if changed, used := w.changed(), w.used("changes_per_day"); changed != c.changed || used != c.used {
				t.Errorf("%d changes and %d units, want %d and %d", changed, used, c.changed, c.used)
			}
			// The journal has every change there was, and a call that did its work without one.
			want := c.changed
			if c.changed == 0 && c.first == http.StatusOK {
				want = 1
			}
			if n := w.lines(addonCallLine); n != want {
				t.Errorf("%d lines of the journal, want %d", n, want)
			}
		})
	}
}

// Work a handler leaves behind it runs its transactions as its own: they are not the action, and
// the taken key does not stop them.
func TestAddonActionLeavesLaterWorkAlone(t *testing.T) {
	w := newChangeWorld(t, changeStore(t))
	var left context.Context
	w.updateUser = func(ctx context.Context) error { left = context.WithoutCancel(ctx); return nil }
	expect(t, "the call", w.update("k"), http.StatusOK, "")
	if err := w.change(left); err != nil || w.changed() != 1 || w.lines(addonCallLine) != 1 {
		t.Errorf("the work after it: %v, %d changes, %d lines", err, w.changed(), w.lines(addonCallLine))
	}
}

// clashingJournal meets a conflict of the database the first time.
type clashingJournal struct {
	audit.Journal
	clashes int
}

func (j *clashingJournal) Open(ctx context.Context, q *db.Queries, now time.Time, e audit.Entry) (int64, error) {
	if j.clashes++; j.clashes == 1 {
		return 0, &pgconn.PgError{Code: "40001"}
	}
	return j.Journal.Open(ctx, q, now, e)
}

// A conflict runs the transaction again and leaves one of everything (store.Tx).
func TestAddonActionOnceAfterAConflict(t *testing.T) {
	w := newChangeWorld(t, changeStore(t))
	journal := &clashingJournal{}
	w.gate.Journal = journal
	w.reckons("extend-user")
	w.extendUser = func(ctx context.Context) error {
		return w.change(ctx, func(ctx context.Context) {
			action.Spend(ctx, action.Days, 3)
			action.Created(ctx, v3auth.ResourceTopup, 5)
		})
	}
	expect(t, "the call", w.extend("k"), http.StatusOK, "")
	got := []int64{int64(journal.clashes), w.changed(), w.used("days_per_day"), w.lines(addonCallLine),
		w.count(`SELECT count(*) FROM addon_idempotency WHERE status = 200`), w.count(`SELECT count(*) FROM addon_object_access`)}
	if !slices.Equal(got, []int64{2, 1, 3, 1, 1, 1}) {
		t.Errorf("attempts, changes, days, lines, keys, objects: %v", got)
	}
}

// reckons opens op, an operation of a body budget, for the test.
func (w *changeWorld) reckons(op string) {
	was := reckonedOps[op]
	addonReckons(op)
	w.t.Cleanup(func() { reckonedOps[op] = was })
}

// What an action spends of the budgets of its body it tells itself, in its transaction: past the
// rest of the window the change is undone and answers 429, past the whole window 403, and an
// action that tells nothing does not commit (§4.6).
func TestAddonActionReckonsItsBudget(t *testing.T) {
	st := changeStore(t)
	spend := func(b action.Budget, amounts ...int64) func(context.Context) {
		return func(ctx context.Context) {
			for _, n := range amounts {
				action.Spend(ctx, b, n)
			}
		}
	}
	for _, c := range []struct {
		name   string
		tell   func(ctx context.Context)
		status int
		value  string
		days   int64 // spent after, of the 30 a day with 20 spent before
	}{
		{"what is left", spend(action.Days, 4, 6), 200, "", 30},
		{"within the bounds", action.Checked, 200, "", 20},
		{"more than is left", spend(action.Days, 11), 429, "days_per_day", 20},
		{"more than a window holds", spend(action.Days, 31), 403, "days_per_day", 20},
		{"a negative amount", spend(action.Days, -5), 403, "days_per_day", 20},
		{"a budget the admin left at zero", spend(action.Bytes, 1), 403, "bytes_per_day", 20},
		{"nothing told", func(context.Context) {}, 500, "", 20},
		{"a unit the scope does not count", spend(action.Money, 1), 500, "", 20},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newChangeWorld(t, st)
			w.reckons("extend-user")
			var told []string
			w.gate.Exhausted = func(_ context.Context, s v3auth.BudgetSpend) { told = append(told, s.Budget) }
			w.extendUser = func(ctx context.Context) error { return w.change(ctx, spend(action.Days, 20)) }
			expect(t, "20 days", w.extend("before"), http.StatusOK, "")
			w.extendUser = func(ctx context.Context) error { return w.change(ctx, c.tell) }
			got := w.extend("k")
			if got.status != c.status || got.value != c.value || (got.retryAfter != "") != (c.status == http.StatusTooManyRequests) {
				t.Errorf("%d, value %q, Retry-After %q: %s", got.status, got.value, got.retryAfter, got.body)
			}
			if (len(told) == 1) != (c.status == http.StatusTooManyRequests) {
				t.Errorf("the admin is told of %v", told)
			}
			done := int64(1)
			if c.status == http.StatusOK {
				done = 2
			}
			if w.changed() != done || w.used("days_per_day") != c.days || w.count(`SELECT count(*) FROM addon_idempotency`) != done {
				t.Errorf("%d changes, %d days, want %d and %d", w.changed(), w.used("days_per_day"), done, c.days)
			}
		})
	}
}

// Fifty subscriptions made by one call spend fifty: the unit the call has spent before counts.
func TestReckonCountsTheUnitOfTheCall(t *testing.T) {
	p := v3auth.Principal{IID: "i", Tier: addonauth.TierCommunity, Grant: addonauth.Grant{"users:create": {Limits: map[string]int64{"users_per_day": 60}}}}
	mark := mustMark(t, "create-users-batch")
	ledger := new(action.Ledger)
	action.Spend(action.With(context.Background(), action.Call{Ledger: ledger}), action.Subscriptions, 50)
	got, err := reckon(p, mark, ledger, addonSpends(p, mark.Scope, v3Start), v3Start)
	if err != nil || len(got) != 1 || got[0].Budget != "users_per_day" || got[0].Amount != 49 {
		t.Errorf("over the unit of the call: %+v, %v", got, err)
	}
}

// By an event alone an addon learns that its action is done and nothing of the object: a success
// is 204 without a body, a repeated one too, and every refusal the same 404. The journal has the
// reason, once (§4.1, И5).
func TestAddonActionByAnEvent(t *testing.T) {
	w := newChangeWorld(t, changeStore(t))
	w.tokens.grant = addonauth.Grant{"users:grant": {Objects: []addonauth.Selector{addonauth.SelectorEvent}, Limits: map[string]int64{"days_per_day": 30}}}
	w.objects.by = addonauth.SelectorEvent
	w.reckons("extend-user")
	w.extendUser = func(ctx context.Context) error {
		return w.change(ctx, func(ctx context.Context) { action.Spend(ctx, action.Days, 1) })
	}
	for _, try := range []string{"first", "again"} {
		if got := w.extend("evt:9:0"); got.status != http.StatusNoContent || got.body != "" {
			t.Errorf("%s: %d %q, want 204 without a body", try, got.status, got.body)
		}
	}
	if n := w.count(`SELECT count(*) FROM addon_idempotency WHERE status = 204 AND body = ''`); n != 1 || w.changed() != 1 {
		t.Errorf("%d answers without a body, %d changes", n, w.changed())
	}
	var answers []string
	for _, refusal := range []error{huma.Error409Conflict("user_disabled"), huma.Error404NotFound("not found"),
		huma.ErrorWithHeaders(huma.Error429TooManyRequests("reissue_cooldown"), http.Header{"Retry-After": {"60"}})} {
		w.extendUser = func(context.Context) error { return refusal }
		for range 2 {
			got := w.extend("evt:10:0")
			expect(t, refusal.Error(), got, http.StatusNotFound, "object_denied")
			if answers = append(answers, got.body+got.retryAfter); got.body+got.retryAfter != answers[0] {
				t.Errorf("%v is told from another refusal: %s%s", refusal, got.body, got.retryAfter)
			}
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.call_refused' AND addon_iid = 'inst1' AND details::JSONB->>'refused' = $1`, refusal.Error()); n != 1 {
			t.Errorf("%v: %d lines of the journal, want 1", refusal, n)
		}
	}
	w.extendUser = func(context.Context) error {
		return huma.Error503ServiceUnavailable("node of the subscription is away")
	}
	expect(t, "a failure", w.extend("evt:11:0"), http.StatusInternalServerError, "internal error")
	// A refusal of the budget says nothing of the object and keeps its code.
	w.extendUser = func(ctx context.Context) error {
		return w.change(ctx, func(ctx context.Context) { action.Spend(ctx, action.Days, 30) })
	}
	expect(t, "the budget", w.extend("evt:12:0"), http.StatusTooManyRequests, "budget_exhausted")
}

// muteJournal cannot fill a line.
type muteJournal struct{ audit.Journal }

func (muteJournal) Fill(context.Context, *db.Queries, int64, audit.Entry) error {
	return errors.New("gone")
}

// The line of the action is written with it and takes what the handler tells first; the handler's
// others are lines of their own. When it cannot, who did what to what is there all the same (§6.9).
func TestAddonActionInTheJournal(t *testing.T) {
	st := changeStore(t)
	const of = `SELECT count(*) FROM audit_log WHERE action = $1 AND admin_id IS NULL AND addon_iid = 'inst1' AND target_type = 'user' AND target_id = '7'
		AND details::JSONB @> '{"actor": "addon:inst1", "addon_ref": "acme/bot", "addon_version": "1.0.0"}'`
	const call = ` AND details::JSONB @> '{"operation": "update-user", "idempotency_key": "k"}'`
	for _, c := range []struct {
		name    string
		journal ActionJournal
		early   bool // the handler tells of it in the transaction
		want    map[string]int64
	}{
		{"told after the commit", audit.Journal{}, false, map[string]int64{"user.update": 1, addonCallLine: 0}},
		{"told in the transaction", audit.Journal{}, true, map[string]int64{"user.update": 1, addonCallLine: 0}},
		{"not filled", muteJournal{}, false, map[string]int64{"user.update": 0, addonCallLine: 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newChangeWorld(t, st)
			w.gate.Journal = c.journal
			w.updateUser = func(ctx context.Context) error {
				tell := func(ctx context.Context) {
					w.h.audit(ctx, 1, "user.update", "user", "7", map[string]any{"was": "b"})
					w.h.audit(ctx, 1, "user.moved", "user", "7", nil)
				}
				if c.early {
					return w.change(ctx, tell)
				}
				defer tell(ctx)
				return w.change(ctx)
			}
			expect(t, "the call", w.update("k"), http.StatusOK, "")
			for line, want := range c.want {
				if n := w.count(of+call, line); n != want {
					t.Errorf("%d lines %s, want %d", n, line, want)
				}
			}
			if n := w.count(of, "user.moved"); n != 1 {
				t.Errorf("%d lines of the handler's second, want 1", n)
			}
			if n := w.count(`SELECT count(*) FROM audit_log`); n != 2 {
				t.Errorf("%d lines in all, want 2", n)
			}
		})
	}
}

// What is too large, or past what an installation may have kept, is not kept: the action is
// done, and the retry learns that. Another installation has room of its own (§6.5).
func TestAddonAnswerThatIsNotKept(t *testing.T) {
	w := newChangeWorld(t, changeStore(t))
	w.updateUser = func(ctx context.Context) error { return w.change(ctx) }
	ctx := context.Background()
	keep := func(key string, size int) int {
		t.Helper()
		a := &addonAction{gate: w.gate, p: testPrincipal(), call: keyedCall{iid: "inst1", key: key, sha: strings.Repeat("0", 64)}, at: v3Start}
		err := w.st.Tx(ctx, func(q *db.Queries) error {
			_, err := w.gate.Idempotency.Reserve(ctx, q, v3auth.IdempotencyRecord{IID: a.call.iid, Key: key, RequestSHA256: a.call.sha, CreatedAt: a.at})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		w.h.addonKeep(ctx, "update-user", a, http.StatusOK, make([]byte, size))
		kept, _, err := w.gate.Idempotency.Stored(ctx, w.st.Q, a.call.iid, key, a.at)
		if err != nil {
			t.Fatal(err)
		}
		return kept.Status
	}
	if got := keep("fits", keptAnswerMax); got != http.StatusOK {
		t.Errorf("256 KiB: status %d", got)
	}
	if got := keep("large", keptAnswerMax+1); got != v3auth.AnswerLost {
		t.Errorf("256 KiB and a byte: status %d", got)
	}
	expectRoom := func(name, iid string, size int64, at time.Time, inDatabase int64, want bool) {
		t.Helper()
		if ok, err := w.gate.kept.take(iid, size, at, func() (int64, error) { return inDatabase, nil }); err != nil || ok != want {
			t.Errorf("%s: room %v, %v, want %v", name, ok, err, want)
		}
	}
	expectRoom("the rest", "inst1", keptAnswersMax-keptAnswerMax, v3Start, 0, true)
	if got := keep("more", 1); got != v3auth.AnswerLost {
		t.Errorf("past 32 MiB: status %d", got)
	}
	expectRoom("another installation", "other", 1, v3Start, 0, true)
	expectRoom("counted anew, the old ones are gone", "inst1", 1, v3Start.Add(keptRecount), 0, true)
}

// The refusals of a day the journal is told of have an end, by installation.
func TestToldRefusalsAreBounded(t *testing.T) {
	var told toldRefusals
	n := 0
	for i := range toldRefusalsMax + 10 {
		if told.first("a", strings.Repeat("x", i), v3Start) {
			n++
		}
	}
	if n != toldRefusalsMax || !told.first("b", "", v3Start) || told.first("b", "", v3Start) || !told.first("a", "", v3Start.Add(toldRefusalsFor)) {
		t.Errorf("told of %d refusals", n)
	}
}

// Only an operation the contract gives a body budget says that it reckons one, and what the
// contract wants without a line of the journal has no key, so nothing writes one for it (§6.9).
func TestAddonActionContract(t *testing.T) {
	for _, op := range []string{"update-user", "no-such-operation"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: taken for an operation of a body budget", op)
				}
			}()
			addonReckons(op)
		}()
	}
	for _, op := range []string{"set-account-menu", "set-account-current"} {
		if mustMark(t, op).Idempotency {
			t.Errorf("%s: takes a key, and its line goes to the journal with it", op)
		}
	}
}
