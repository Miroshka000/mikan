package api

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// addonCallLine is the line of the journal of an addon's change until its handler says what it
// did, and for good when it says nothing.
const addonCallLine = "addon.call"

// addonRefusedLine is the line of a change by an event that was refused (auditEventRefusal).
const addonRefusedLine = "addon.call_refused"

// errKeyTaken is a key another process of the panel took while the action ran.
var errKeyTaken = errors.New("the key was taken meanwhile")

// keyedCall is one mutation by its key and the sha256 of its request (requestSHA256).
type keyedCall struct{ iid, key, sha string }

// addonAction is one change an addon makes under its Idempotency-Key, the companion
// (store.Companion) of the transaction its handler makes it in. In that transaction, so that they
// are there if and only if the change is, it writes the key without the answer yet, what the change
// spends of the budgets of its body, the objects it made and the line of the journal (§4.6, §4.7,
// §6.7, §6.9). The answer goes to the key after it, what the handler tells the journal to the line.
type addonAction struct {
	gate *AddonGate
	p    v3auth.Principal
	mark addonauth.Mark
	call keyedCall
	at   time.Time
	// byEvent: the event the key names is all that opens the object to the addon (§4.1, И5), so the
	// answer tells nothing of the object.
	byEvent bool
	// silent: a success is told without a body, by an event and under scopes of no objects alike.
	silent bool
	// line is the call as the journal has it when the handler says nothing.
	line audit.Entry
	// prepaid is what the call spent before the action, a unit of each counter of its scopes.
	prepaid []v3auth.BudgetSpend
	ledger  *action.Ledger
	// outside: the work of the call went outside the panel (markOutsideWork).
	outside atomic.Bool

	mu sync.Mutex
	// Of the last attempt of the transaction: why Commit rolled it back, whether Commit wrote it all
	// (it may stand then, though the panel was not told that it committed), what it spent and the id
	// of its line, 0 without one.
	failed  error
	written bool
	spent   []v3auth.BudgetSpend
	lineID  int64

	committed bool
	// over: the handler is done. A transaction its context runs from then on, in work it left behind
	// it, is not the action.
	over   bool
	filled bool          // the handler's first line went to lineID
	told   []audit.Entry // the handler's lines from before the commit
}

var _ store.Companion = (*addonAction)(nil)

// newAddonAction is the change call the admission in lets through by the operation of ctx.
func newAddonAction(ctx huma.Context, gate *AddonGate, in admission, mark addonauth.Mark, call keyedCall, now time.Time) *addonAction {
	kind, id := addonTarget(ctx, mark)
	p := in.p
	var prepaid []v3auth.BudgetSpend
	for _, scope := range in.scopes {
		prepaid = append(prepaid, addonSpends(p, scope, now)...)
	}
	if in.answers {
		prepaid = slices.DeleteFunc(prepaid, func(s v3auth.BudgetSpend) bool { return s.Budget == messagesBudget })
	}
	return &addonAction{gate: gate, p: p, mark: mark, call: call, at: now, ledger: new(action.Ledger), prepaid: prepaid,
		byEvent: in.byEvent, silent: in.byEvent || in.silent,
		line: audit.Entry{Action: addonCallLine, TargetType: kind, TargetID: id, IP: clientOf(ctx.Context()).IP,
			Details: withAuditActor(map[string]any{"operation": ctx.Operation().OperationID, "idempotency_key": call.key}, addonAuditActor(p))}}
}

// addonTarget is the object a call names: that of the mark, or the account of an interaction.
func addonTarget(ctx huma.Context, mark addonauth.Mark) (kind, id string) {
	if mark.Object != nil {
		return mark.Object.Resource, objectID(ctx, *mark.Object)
	}
	if account := ctx.Param(accountParam); account != "" {
		return v3auth.ResourceAccount, account
	}
	return "", ""
}

// asAddon is ctx of a call of p, as the handlers and the domain see it.
func asAddon(ctx context.Context, p v3auth.Principal, ledger *action.Ledger) context.Context {
	return action.With(v3auth.WithPrincipal(ctx, p), action.Call{Actor: action.Addon, AddonIID: p.IID, AddonRef: p.Ref, Ledger: ledger})
}

// context is ctx for the handler: the first transaction it commits is the action.
func (a *addonAction) context(ctx context.Context) context.Context {
	ctx = context.WithValue(asAddon(ctx, a.p, a.ledger), keyAddonAction, a)
	return store.WithCompanion(context.WithValue(ctx, keyOutsideWork, &a.outside), a)
}

// Begin implements store.Companion.
func (a *addonAction) Begin() {
	if !a.isOver() {
		a.startAttempt()
	}
}

// Commit implements store.Companion: it changes the database alone, as a conflict runs it again.
func (a *addonAction) Commit(ctx context.Context, q *db.Queries) error {
	if a.isOver() {
		return nil
	}
	return a.attempt(ctx, q)
}

// Committed implements store.Companion.
func (a *addonAction) Committed() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.committed = a.committed || !a.over
}

func (a *addonAction) isOver() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.over
}

func (a *addonAction) startAttempt() {
	a.ledger.Reset()
	a.settle(nil, false, nil, 0)
}

func (a *addonAction) attempt(ctx context.Context, q *db.Queries) error {
	spent, lineID, err := a.write(ctx, q)
	a.settle(err, err == nil, spent, lineID)
	return err
}

func (a *addonAction) settle(failed error, written bool, spent []v3auth.BudgetSpend, lineID int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failed, a.written, a.spent, a.lineID = failed, written, spent, lineID
}

// finish ends the handler's part. What goes with an action that ran no transaction of its own, as it
// changes nothing in the panel's database (a check of a node, a reset of connections), is then
// written in one here when the handler answers that it is done. What such an action told of its
// budgets was told outside the transaction and does not count.
func (a *addonAction) finish(ctx context.Context, done bool) {
	alone := done && a.outcome().untouched()
	a.mu.Lock()
	a.over = true
	a.mu.Unlock()
	if !alone {
		return
	}
	err := a.gate.Tx(ctx, func(q *db.Queries) error {
		a.startAttempt()
		return a.attempt(ctx, q)
	})
	a.mu.Lock()
	defer a.mu.Unlock()
	a.committed = err == nil
}

func (a *addonAction) write(ctx context.Context, q *db.Queries) (spent []v3auth.BudgetSpend, lineID int64, err error) {
	free, err := a.gate.Idempotency.Reserve(ctx, q, v3auth.IdempotencyRecord{IID: a.call.iid, Key: a.call.key, RequestSHA256: a.call.sha, CreatedAt: a.at})
	if err != nil {
		return nil, 0, err
	}
	if !free {
		return nil, 0, errKeyTaken
	}
	if spent, err = reckon(a.p, a.mark, a.ledger, a.prepaid, a.at); err != nil {
		return nil, 0, err
	}
	if err := spendBudgets(ctx, a.gate.Budgets, q, spent); err != nil {
		return nil, 0, err
	}
	if made := ownObjects(a.ledger.Created()); len(made) > 0 {
		if err := a.gate.Access.RecordOwn(ctx, q, a.p.IID, made); err != nil {
			return nil, 0, err
		}
	}
	// An operation of no scope is the addon's own business (request-addon-grant), whose line its
	// handler writes in the transaction itself.
	if a.mark.Scope == "" {
		return spent, 0, nil
	}
	lineID, err = a.gate.Journal.Open(ctx, q, a.at, a.line)
	return spent, lineID, err
}

func ownObjects(made []action.Object) []v3auth.ObjectKey {
	keys := make([]v3auth.ObjectKey, len(made))
	for i, o := range made {
		keys[i] = v3auth.ObjectKey{Kind: o.Kind, ID: strconv.FormatInt(o.ID, 10)}
	}
	return keys
}

// actionOutcome is what came of the transaction of an action.
type actionOutcome struct {
	happened bool  // it committed
	failed   error // the companion rolled it back for it
	// unknown: all was written, and the commit brought an error: a broken connection leaves open
	// whether the database took it.
	unknown bool
}

// untouched: the call has run no transaction, or its last one failed by itself.
func (o actionOutcome) untouched() bool { return !o.happened && o.failed == nil && !o.unknown }

func (a *addonAction) outcome() actionOutcome {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.committed {
		return actionOutcome{happened: true}
	}
	return actionOutcome{failed: a.failed, unknown: a.written}
}

// allSpent is what the call has spent, before the action and in it.
func (a *addonAction) allSpent() []v3auth.BudgetSpend {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append(append([]v3auth.BudgetSpend(nil), a.prepaid...), a.spent...)
}

// takeLine says where the line e of the handler goes: to the line id of the action, when it is
// the first one, to those that wait for the commit, or, with neither, to a line of its own.
func (a *addonAction) takeLine(e audit.Entry) (id int64, waits bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.committed && !a.over {
		a.told = append(a.told, e)
		return 0, true
	}
	if !a.committed || a.filled {
		return 0, false
	}
	a.filled = true
	return a.lineID, false
}

func (a *addonAction) takeTold() []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	told := a.told
	a.told = nil
	return told
}

// auditAction gives e, a line the handler of an addon's change has for the journal, to the line
// the change was written with. false: e is a line of its own. One that cannot be filled stays as
// the transaction wrote it: who, what and over what object it says.
func (h *handlers) auditAction(ctx context.Context, e audit.Entry) bool {
	a, ok := ctx.Value(keyAddonAction).(*addonAction)
	if !ok {
		return false
	}
	id, waits := a.takeLine(e)
	if waits || id == 0 {
		return waits
	}
	e.Details = withAuditActor(e.Details, callDetails(a.line))
	// The line is filled though the addon has gone, but its answer does not wait for long.
	fill, cancel := context.WithTimeout(context.WithoutCancel(ctx), afterActionTimeout)
	defer cancel()
	if err := a.gate.Journal.Fill(fill, h.d.Store.Q, id, e); err != nil {
		h.d.Log.Warn("audit write failed", "action", e.Action, "err", err)
	}
	return true
}

// callDetails are the details of the line of an action: the operation, the key and who acted.
func callDetails(line audit.Entry) map[string]any {
	details, _ := line.Details.(map[string]any)
	return maps.Clone(details)
}

// auditTold writes the lines the handler had before the action committed, or though it did not.
func (h *handlers) auditTold(ctx context.Context, a *addonAction) {
	ctx = context.WithValue(ctx, keyAddonAction, a)
	for _, e := range a.takeTold() {
		if !h.auditAction(ctx, e) {
			h.auditLine(ctx, e)
		}
	}
}

// auditEventRefusal tells the admin's journal why a change by an event was refused: the addon is
// told nothing of it (writeUndone). A refusal repeated is one line a day.
func (h *handlers) auditEventRefusal(ctx context.Context, a *addonAction, answer []byte) {
	code := refusalCode(answer)
	if code == "" {
		h.d.Log.Debug("addon action by an event: the refusal is no problem")
	}
	if !a.gate.eventRefusals.first(a.p.IID, a.call.key+" "+code, a.at) {
		return
	}
	e := a.line
	details := callDetails(a.line)
	details["refused"] = code
	e.Action, e.Details = addonRefusedLine, details
	h.auditLine(ctx, e)
}

// decidedByEvent: nothing but the event of the call's key opens the object. The resolver looks
// for the event last (v3auth.ObjectResolver), so it stands alone only then.
func decidedByEvent(object *addonauth.ObjectMatch) bool {
	return object != nil && len(object.Selectors) == 1 && object.Selectors[0] == addonauth.SelectorEvent
}

// objectID is the id a call gives of the object ref.
func objectID(ctx huma.Context, ref addonauth.ObjectRef) string {
	if ref.From == "query" {
		return ctx.Query(ref.Name)
	}
	return ctx.Param(ref.Name)
}

// answerLost is the refusal of a change whose key is taken and whose answer is not kept.
func answerLost(lang spec.Lang) *v3auth.Problem {
	return v3auth.NewProblem(addonauth.CodeIdempotencyAnswerLost, lang)
}
