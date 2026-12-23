package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// actionCall is a call of testdata/action_calls.json, made by the admin's session or by an
// addon: an operation some scope opens to an addon and that changes something. A string of path
// or body that starts with $ stands for a fixture (actionFixtures).
type actionCall struct {
	Op     string            `json:"op"`
	Case   string            `json:"case"`  // tells the calls of one operation apart
	Addon  bool              `json:"addon"` // an addon makes it: the one way to an operation of addon_api.yaml
	Path   map[string]string `json:"path"`
	Body   any               `json:"body"`
	Status int               `json:"status"` // 4xx: a call refused by what the panel holds
	// Transactions is how many the call commits when it is not one, and Why says why.
	Transactions *int   `json:"transactions"`
	Why          string `json:"why"`
}

func (c actionCall) name() string { return strings.TrimSuffix(c.Op+"/"+c.Case, "/") }

func (c actionCall) refused() bool { return c.Status >= http.StatusBadRequest }

func (c actionCall) transactions() int {
	switch {
	case c.refused():
		return 0
	case c.Transactions == nil:
		return 1
	}
	return *c.Transactions
}

// loadActionCalls reads the table.
func loadActionCalls(t *testing.T) []actionCall {
	t.Helper()
	raw, err := os.ReadFile("testdata/action_calls.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	var calls []actionCall
	if err := dec.Decode(&calls); err != nil {
		t.Fatal(err)
	}
	return calls
}

// actionsWithoutTransaction change nothing in the panel's database, so there is no transaction
// of theirs to keep an addon's key and the journal's line in: those are written after the
// action, and a retry in between does no harm. The list is closed. Any other operation makes
// its change in one transaction, or nothing holds the two together. A retry of
// send-subscription-link sends the subscriber his own link again, a minute later at the soonest.
var actionsWithoutTransaction = []string{"check-node", "check-node-geo", "check-node-regions", "check-node-russia", "reset-user-connections", "send-subscription-link"}

// needsActionCall: the operation changes something under a scope of an addon. Those of
// addon_api.yaml, which addons alone call, are among them: invoices, top-ups and the balance.
func needsActionCall(mark addonauth.Mark) bool { return mark.Idempotency && mark.Scope != "" }

// Every operation that a scope opens to addons and that changes something has a call in the
// table, so that TestActionIsOneTransaction runs it: a new one fails here until it has.
func TestActionCallsCoverTheContract(t *testing.T) {
	inTable, without, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range loadActionCalls(t) {
		if seen[c.name()] {
			t.Errorf("%s: twice in the table", c.name())
		}
		seen[c.name()] = true
		if (c.Transactions == nil) != (c.Why == "") {
			t.Errorf("%s: transactions and why go together", c.name())
		}
		if mustMark(t, c.Op).AddonOnly && !c.Addon {
			t.Errorf("%s: only an addon calls it, the call needs addon: true", c.name())
		}
		if c.refused() {
			continue
		}
		inTable[c.Op] = true
		if c.transactions() == 0 {
			without[c.Op] = true
		}
	}
	for id := range registeredOps(t) {
		mark, _ := addonauth.MarkOf(id)
		if changes := needsActionCall(mark); changes != inTable[id] {
			t.Errorf("%s: changes something under a scope of an addon: %v, has a call in testdata/action_calls.json: %v", id, changes, inTable[id])
		}
		delete(inTable, id)
	}
	for id := range inTable {
		t.Errorf("%s of testdata/action_calls.json is no operation of the panel", id)
	}
	for _, id := range []string{"credit-account-balance", "update-account-topup", "unlink-user"} {
		if !needsActionCall(mustMark(t, id)) {
			t.Errorf("%s would be registered without a call in testdata/action_calls.json", id)
		}
	}
	if got := slices.Sorted(maps.Keys(without)); !slices.Equal(got, actionsWithoutTransaction) {
		t.Errorf("without a transaction: %v, the closed list is %v", got, actionsWithoutTransaction)
	}
}

// actionMark is the query the test's companion leaves, last, in the transaction it goes with:
// no operation of the table runs it.
const actionMark = "SetNodeState"

func markingCompanion() *storetest.Companion {
	return &storetest.Companion{OnCommit: func(ctx context.Context, q *db.Queries) error {
		return q.SetNodeState(ctx, db.SetNodeStateParams{Key: "action", Value: "done"})
	}}
}

func isMarked(statements []storetest.Statement) bool {
	return len(statements) > 0 && statements[len(statements)-1].Name == actionMark
}

// journalLine is the one statement an operation may write with outside its transaction: the
// line h.audit adds after the action.
const journalLine = "InsertAudit"

// An operation makes its change in one transaction, and the companion of the call goes with
// that one: what an addon's call is kept by (its key, what it spent, who did it) is there if
// and only if the change is. The world is one for the whole table; every call has objects of
// its own.
func TestActionIsOneTransaction(t *testing.T) {
	w := newActionWorld(t)
	calls := loadActionCalls(t)
	for _, c := range calls {
		t.Run(c.name(), func(t *testing.T) {
			a := w.prepare(t, c)
			for _, path := range a.missing {
				a.isRefused(t, path)
			}
			if c.transactions() > 0 {
				a.isTakenBack(t)
			}
			a.happens(t)
		})
	}
	// A user, a reissue or a device that finds no free slot has the pool topped up and is made on
	// the second try. The slots are not the action: the companion waits for the second try.
	for _, name := range []string{"create-user", "create-users-batch", "reissue-user", "unbind-device/the place of the apps without an id"} {
		t.Run("no slots left/"+name, func(t *testing.T) {
			i := slices.IndexFunc(calls, func(c actionCall) bool { return c.name() == name })
			if i < 0 {
				t.Fatal("not in the table")
			}
			a := w.prepare(t, calls[i])
			w.exec(t, `UPDATE slots SET state = 'burned' WHERE state = 'free'`)
			a.happensAfterSlots(t)
		})
	}
}

// preparedCall is a call of the table with its fixtures made.
type preparedCall struct {
	w            *actionWorld
	c            actionCall
	method, path string
	body         any
	missing      []string // the path with each of its parameters in turn naming nothing there is
}

func (w *actionWorld) prepare(t *testing.T, c actionCall) preparedCall {
	t.Helper()
	f := &actionFixtures{w: w, t: t, made: map[string]any{}}
	mark := mustMark(t, c.Op)
	a := preparedCall{w: w, c: c, method: mark.Method, path: f.path(mark.Path, c.Path), body: f.fill(c.Body)}
	for param := range c.Path {
		if param == accountParam {
			continue // the middleware holds it to the interaction (addonInteraction)
		}
		others := maps.Clone(c.Path)
		others[param] = "999999999"
		a.missing = append(a.missing, f.path(mark.Path, others))
	}
	return a
}

// run makes the call on path with companion: what it answered, the transactions it committed
// and what it wrote outside any.
func (a preparedCall) run(t *testing.T, path string, companion store.Companion) (status int, answer string, committed [][]storetest.Statement, writes []string) {
	t.Helper()
	a.w.clock.Add(int64(speedTestCooldown / time.Second)) // the speed test of a node waits that long after another
	a.w.trace.Take()
	ctx := store.WithCompanion(context.Background(), companion)
	if a.c.Addon {
		ctx = v3auth.WithAddonListener(ctx)
	}
	got := a.w.send(ctx, t, a.method, path, a.body)
	committed, outside := a.w.trace.Take()
	for _, s := range outside {
		if s.Writes {
			writes = append(writes, s.Name)
		}
	}
	return got.Code, got.Body.String(), committed, writes
}

// isRefused: a call the operation refuses commits nothing, not even a transaction that changed
// nothing: the companion would keep the call as one that happened. An operation may take what
// is not there for nothing to do and succeed.
func (a preparedCall) isRefused(t *testing.T, path string) {
	t.Helper()
	status, answer, committed, writes := a.run(t, path, markingCompanion())
	if status >= http.StatusInternalServerError {
		t.Errorf("%s: answered %d %s", path, status, answer)
	}
	if status >= http.StatusBadRequest && (len(committed) != 0 || len(writes) != 0) {
		t.Errorf("%s: refused with %d %s, committed %v and wrote %v", path, status, answer, committed, writes)
	}
}

// isTakenBack: a companion that refuses leaves nothing of the change, so that the very same
// call may be made again, and the operation does not pass the refusal for a success.
func (a preparedCall) isTakenBack(t *testing.T) {
	t.Helper()
	status, answer, committed, writes := a.run(t, a.path, &storetest.Companion{OnCommit: func(context.Context, *db.Queries) error { return errors.New("refused") }})
	if status != http.StatusInternalServerError {
		t.Errorf("refused by the companion, answered %d %s", status, answer)
	}
	if len(committed) != 0 {
		t.Errorf("refused by the companion, committed %v", committed)
	}
	if slices.ContainsFunc(writes, func(name string) bool { return name != journalLine }) {
		t.Errorf("refused by the companion, wrote %v", writes)
	}
}

// happens: the call answers and commits as the table says, the first transaction with the
// companion.
func (a preparedCall) happens(t *testing.T) {
	t.Helper()
	companion := markingCompanion()
	status, answer, committed, writes := a.run(t, a.path, companion)
	if status != a.c.Status {
		t.Fatalf("answered %d %s, want %d", status, answer, a.c.Status)
	}
	if len(committed) != a.c.transactions() {
		t.Errorf("committed %d transactions, want %d: %v", len(committed), a.c.transactions(), committed)
	}
	if want := min(a.c.transactions(), 1); companion.Commits != want {
		t.Errorf("the companion was told of %d commits, want %d", companion.Commits, want)
	}
	for i, statements := range committed {
		if isMarked(statements) != (i == 0) {
			t.Errorf("the companion goes with the first transaction alone: %d is %v", i+1, statements)
		}
	}
	if slices.ContainsFunc(writes, func(name string) bool { return name != journalLine }) {
		t.Errorf("wrote outside the transaction: %v", writes)
	}
}

func (a preparedCall) happensAfterSlots(t *testing.T) {
	t.Helper()
	companion := markingCompanion()
	status, answer, committed, _ := a.run(t, a.path, companion)
	if status != a.c.Status {
		t.Fatalf("answered %d %s, want %d", status, answer, a.c.Status)
	}
	if len(committed) != 2 {
		t.Fatalf("committed %v, want the slots and the action", committed)
	}
	addsSlots := slices.ContainsFunc(committed[0], func(s storetest.Statement) bool { return s.Name == "InsertSlots" })
	if !addsSlots || isMarked(committed[0]) || !isMarked(committed[1]) || companion.Commits != 1 {
		t.Errorf("the companion, told of %d commits, goes with the second: %v", companion.Commits, committed)
	}
}

// path is the operation's with the parameters of the call filled in.
func (f *actionFixtures) path(path string, params map[string]string) string {
	f.t.Helper()
	for _, param := range slices.Sorted(maps.Keys(params)) {
		path = strings.ReplaceAll(path, "{"+param+"}", url.PathEscape(fmt.Sprint(f.fill(params[param]))))
	}
	if strings.Contains(path, "{") {
		f.t.Fatalf("%s: the call gives no value of a parameter", path)
	}
	return path
}

// fill is v, a value of the table, with the fixtures in place of their names.
func (f *actionFixtures) fill(v any) any {
	f.t.Helper()
	switch v := v.(type) {
	case string:
		if name, ok := strings.CutPrefix(v, "$"); ok {
			return f.get(name)
		}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = f.fill(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = f.fill(item)
		}
		return out
	}
	return v
}
