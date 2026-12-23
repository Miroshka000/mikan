package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

const (
	// addonBodyMax bounds what an addon sends in one request (§6.5).
	addonBodyMax = 1 << 20
	// addonShortBodyMax bounds a call that has only a few short fields to send: most calls of the
	// protocol, the handshake among them, which anyone who reaches the listener may send. Decoding a
	// body takes tens of times its size in memory.
	addonShortBodyMax = 16 << 10
)

// afterActionTimeout bounds what the panel writes once an action is done: the addon's request may
// be gone by then, and the action is kept all the same.
const afterActionTimeout = 15 * time.Second

// errOutcomeUnknown is an action whose handler answers a success though the panel does not know
// that it committed.
var errOutcomeUnknown = errors.New("the action was not seen to commit")

// budgetExhausted aborts the transaction of the spending: what did not fit.
type budgetExhausted struct {
	spend v3auth.BudgetSpend
	// past: more than the whole limit of a window, so no window ever fits it.
	past bool
}

func (e *budgetExhausted) Error() string { return "budget exhausted: " + e.spend.Budget }

// forGood: no window ever fits the spending. The limit of a budget the admin gave none of is 0.
func (e *budgetExhausted) forGood() bool { return e.past || e.spend.Limit <= 0 }

// addonIdempotent runs a mutation once per Idempotency-Key (§6.7) and spends its budgets (§4.6).
//
// Before the action, in a short transaction, it looks for the key's answer and spends a unit of
// each counter of the call's scopes: the conditional UPDATE of BudgetStore passes no limit. In the
// action's own transaction, which the handler opens, addonAction writes the key, what the action
// spends of the budgets of its body and the line of the journal. After it the answer goes to the
// key. So an action whose key is taken has happened, and no failure in between runs it twice: the
// retry gets the answer, or idempotency_answer_lost.
//
// A refusal changed nothing: its key stays free and its units are given back. A 5xx keeps them
// spent, as its work may have gone out. The key is one addonCall let through (keepableKey).
func (h *handlers) addonIdempotent(ctx huma.Context, next func(huma.Context), in admission, mark addonauth.Mark, body readBody) {
	key := ctx.Header(idempotencyHeader)
	gate := h.d.AddonGate
	if !gate.claim(in.p.IID, key) {
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeIdempotencyInProgress, addonLang(ctx)), 0)
		return
	}
	defer gate.release(in.p.IID, key)
	var err error
	if in.answers, err = h.addonAnswers(ctx, in.p, body.raw); err != nil {
		h.addonFail(ctx, "addon answer", err)
		return
	}
	a := newAddonAction(ctx, gate, in, mark, keyedCall{iid: in.p.IID, key: key, sha: requestSHA256(ctx, body.raw)}, h.d.Now())
	if h.addonBeforeAction(ctx, a, body.done) {
		return
	}
	held := &heldAnswer{humaContext: huma.WithContext(ctx, a.context(ctx.Context()))}
	next(body.to(held))
	h.addonAfterAction(ctx, a, held)
}

// requestSHA256 is what a repeated key is held to: the method, the address and the body. The body
// alone would take one action for another, as two deletions have none. A request line has no line break.
func requestSHA256(ctx huma.Context, body []byte) string {
	u := ctx.URL()
	sum := sha256.New()
	_, _ = io.WriteString(sum, ctx.Method()+" "+u.RequestURI()+"\n") // a hash takes every write
	_, _ = sum.Write(body)
	return hex.EncodeToString(sum.Sum(nil))
}

// addonDenied answers a call the grant of p does not let through by d. An action may take its object
// out of the addon's reach itself (it disables a subscription of a segment of active ones), so a retry of
// one that happened is told that it did, by 204 without a body: a refusal would say that nothing
// changed. read is the body when it is read already.
func (h *handlers) addonDenied(ctx huma.Context, p v3auth.Principal, mark addonauth.Mark, d addonauth.Decision, read *readBody) {
	if mark.Idempotency && (d.Code == addonauth.CodeObjectDenied || d.Code == addonauth.CodeBudgetExhausted) && h.addonRepeated(ctx, p.IID, mark, read) {
		return
	}
	h.addonRefuse(ctx, decisionProblem(d, addonLang(ctx)), 0)
}

// addonRepeated: the key of the call has a live action of this very request, or one still at work, and
// the call is answered by it.
func (h *handlers) addonRepeated(ctx huma.Context, iid string, mark addonauth.Mark, read *readBody) bool {
	key, gate := ctx.Header(idempotencyHeader), h.d.AddonGate
	if key == "" {
		return false
	}
	if !gate.claim(iid, key) {
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeIdempotencyInProgress, addonLang(ctx)), 0)
		return true
	}
	defer gate.release(iid, key)
	var kept v3auth.IdempotencyRecord
	var found bool
	err := gate.Tx(ctx.Context(), func(q *db.Queries) error {
		var err error
		kept, found, err = gate.Idempotency.Stored(ctx.Context(), q, iid, key, h.d.Now())
		return err
	})
	if err != nil {
		h.addonFail(ctx, "addon answer", err)
		return true
	}
	if !found {
		return false
	}
	if read == nil {
		body, ok := h.addonBody(ctx, iid, mark)
		if !ok {
			return true
		}
		body.done()
		read = &body
	}
	switch {
	case kept.RequestSHA256 != requestSHA256(ctx, read.raw):
		return false
	case kept.Status == v3auth.AnswerLost:
		h.addonRefuse(ctx, answerLost(addonLang(ctx)), 0)
	default:
		ctx.SetStatus(http.StatusNoContent)
	}
	return true
}

// readAddonBody reads the body of an addon's request, no more than limit: one byte past it is
// answered 413 body_too_large, a body that could not be read 400. false: the request is
// answered.
func (h *handlers) readAddonBody(ctx huma.Context, limit int64) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(ctx.BodyReader(), limit+1))
	switch {
	case err != nil:
		h.d.Log.Debug("addon body not read", "op", ctx.Operation().OperationID, "err", err)
		_ = huma.WriteErr(h.api, ctx, http.StatusBadRequest, "the body could not be read")
		return nil, false
	case int64(len(body)) > limit:
		_ = huma.WriteErr(h.api, ctx, http.StatusRequestEntityTooLarge, "body_too_large")
		return nil, false
	}
	return body, true
}

// markOutsideWork says that the call's work went outside the panel (a probe of a node, a
// Globalping measurement, a geo lookup): a refusal after it, such as the measuring service's
// 429 on a second probe, is no call that did nothing, so its units stay spent. A handler marks
// it once the service has answered, unless the answer is a refusal that sent nothing (a busy
// lock, a node too old): those units are given back. Outside an addon's call it does nothing.
func markOutsideWork(ctx context.Context) {
	if started, ok := ctx.Value(keyOutsideWork).(*atomic.Bool); ok {
		started.Store(true)
	}
}

// addonBeforeAction answers a repeated key or spends the units of the call. true: the request is
// answered. bodyDone ends the turn of a large body before an answer goes out: its reader may be slow.
func (h *handlers) addonBeforeAction(ctx huma.Context, a *addonAction, bodyDone func()) bool {
	gate := a.gate
	var kept v3auth.IdempotencyRecord
	var found bool
	err := gate.Tx(ctx.Context(), func(q *db.Queries) error {
		var err error
		if kept, found, err = gate.Idempotency.Stored(ctx.Context(), q, a.call.iid, a.call.key, a.at); err != nil || found {
			return err
		}
		return spendBudgets(ctx.Context(), gate.Budgets, q, a.prepaid)
	})
	if err != nil || found {
		bodyDone()
	}
	switch {
	case err != nil:
		h.refuseAction(ctx, err)
	case found && kept.RequestSHA256 != a.call.sha:
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeIdempotencyMismatch, addonLang(ctx)), 0)
	case found && kept.Status == v3auth.AnswerLost:
		h.addonRefuse(ctx, answerLost(addonLang(ctx)), 0)
	case found:
		h.replay(ctx, a, kept)
	default:
		return false
	}
	return true
}

func spendBudgets(ctx context.Context, budgets v3auth.BudgetStore, q *db.Queries, spends []v3auth.BudgetSpend) error {
	for _, s := range spends {
		if s.Limit <= 0 { // no window opens it, so there is nothing to wait for (addonauth.Decide)
			return &budgetExhausted{spend: s}
		}
		ok, err := budgets.Spend(ctx, q, s)
		if err != nil {
			return fmt.Errorf("spend %s of %s: %w", s.Budget, s.Scope, err)
		}
		if !ok {
			return &budgetExhausted{spend: s}
		}
	}
	return nil
}

// replay writes the answer kept for the key: a success, as addonKeep keeps no other. It is cut
// anew by the grant of now: a class the admin has closed since does not come out of an old answer.
func (h *handlers) replay(ctx huma.Context, a *addonAction, kept v3auth.IdempotencyRecord) {
	if a.silent {
		ctx.SetStatus(http.StatusNoContent)
		return
	}
	body, ok := h.projected(ctx, a.p, kept.Status, kept.Body)
	if !ok {
		return
	}
	held := &heldAnswer{humaContext: ctx}
	if len(body) > 0 {
		held.SetHeader("Content-Type", "application/json")
	}
	h.release(ctx, held, kept.Status, body)
}

// refuseAction answers a change that did not happen for err, a refusal of the companion or of the
// budgets before it, or the panel's own failure, and gives the status it answered.
func (h *handlers) refuseAction(ctx huma.Context, err error) int {
	var exhausted *budgetExhausted
	switch {
	case errors.As(err, &exhausted):
		return h.refuseSpending(ctx, exhausted)
	case errors.Is(err, errKeyTaken):
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeIdempotencyInProgress, addonLang(ctx)), 0)
		return http.StatusConflict
	}
	h.addonFail(ctx, "addon action", err)
	return http.StatusInternalServerError
}

// refuseSpending is 429 with the end of the window, of which the admin is told, or 403 for an
// amount no window ever fits: another try helps nobody.
func (h *handlers) refuseSpending(ctx huma.Context, e *budgetExhausted) int {
	d := addonauth.Decision{Code: addonauth.CodeBudgetExhausted, Status: http.StatusTooManyRequests, Value: e.spend.Budget}
	if e.forGood() {
		d.Status = http.StatusForbidden
		h.addonRefuse(ctx, decisionProblem(d, addonLang(ctx)), 0)
		return d.Status
	}
	h.addonRefuse(ctx, decisionProblem(d, addonLang(ctx)), e.spend.WindowEnd().Sub(h.d.Now()))
	if exhausted := h.d.AddonGate.Exhausted; exhausted != nil {
		exhausted(ctx.Context(), e.spend)
	}
	return d.Status
}

// addonAfterAction answers for a change once its handler is done, by what came of its
// transaction rather than by the handler's answer alone: a handler may take the companion's
// refusal for a failure of its own.
func (h *handlers) addonAfterAction(ctx huma.Context, a *addonAction, held *heldAnswer) {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx.Context()), afterActionTimeout)
	defer cancel()
	op, done := ctx.Operation().OperationID, v3auth.KeptAnswer(held.Status())
	a.finish(bg, done)
	h.auditTold(bg, a)
	outcome := a.outcome()
	if !outcome.happened && outcome.failed == nil && done {
		outcome.failed = errOutcomeUnknown
	}
	switch {
	case outcome.happened && done:
		h.addonDone(bg, ctx, a, held)
		return
	case outcome.happened && a.ledger.Undone():
		h.addonTakeBack(bg, op, a)
	case outcome.failed != nil:
		h.addonRefund(bg, op, a, h.refuseAction(ctx, outcome.failed))
		return
	default:
		h.addonRefund(bg, op, a, held.Status())
	}
	h.writeUndone(bg, ctx, a, held)
}

// addonDone keeps the answer of an action that happened for its key and gives it. By an event, and
// under scopes of no objects, the addon learns that it is done and nothing of the object.
func (h *handlers) addonDone(bg context.Context, ctx huma.Context, a *addonAction, held *heldAnswer) {
	status, body := held.Status(), held.body.Bytes()
	if a.silent {
		status, body, held.headers = http.StatusNoContent, nil, nil
	} else {
		var ok bool
		if body, ok = h.projected(ctx, a.p, status, body); !ok {
			return
		}
	}
	h.addonKeep(bg, ctx.Operation().OperationID, a, status, body)
	h.release(ctx, held, status, body)
}

// addonKeep keeps the answer for the key. One that cannot be kept stays lost to a retry: the key
// says that the action is done.
func (h *handlers) addonKeep(ctx context.Context, op string, a *addonAction, status int, body []byte) {
	gate, size := a.gate, int64(len(body))
	room := size <= keptAnswerMax
	var err error
	if room {
		room, err = gate.kept.take(a.p.IID, size, a.at, func() (int64, error) { return gate.Idempotency.KeptBytes(ctx, a.p.IID) })
	}
	if err == nil && !room {
		h.d.Log.Info("addon idempotency: no room for the answer", "op", op, "iid", a.p.IID, "bytes", size)
		return
	}
	if err == nil {
		err = gate.Tx(ctx, func(q *db.Queries) error {
			return gate.Idempotency.Finish(ctx, q, a.call.iid, a.call.key, status, body)
		})
	}
	if err != nil {
		h.d.Log.Error("addon idempotency: answer not kept", "op", op, "err", err)
	}
}

// addonRefund gives back what a call spent before the action when it was refused (4xx, huma's 422
// of the schema included): the handler wrote nothing or its transaction was rolled back. One whose
// commit brought an error keeps it spent, as the action may stand. A refund the database fails to
// record leaves the units spent: the log says so.
func (h *handlers) addonRefund(ctx context.Context, op string, a *addonAction, status int) {
	outcome := a.outcome()
	if status < http.StatusBadRequest || status >= http.StatusInternalServerError || outcome.happened || outcome.unknown || a.outside.Load() || len(a.prepaid) == 0 {
		return
	}
	if err := a.gate.Tx(ctx, func(q *db.Queries) error { return refundAll(ctx, a.gate.Budgets, q, a.prepaid) }); err != nil {
		h.d.Log.Error("addon budget: refusal not refunded", "op", op, "err", err)
	}
}

func refundAll(ctx context.Context, budgets v3auth.BudgetStore, q *db.Queries, spends []v3auth.BudgetSpend) error {
	for _, s := range spends {
		if err := budgets.Refund(ctx, q, s); err != nil {
			return err
		}
	}
	return nil
}

// addonTakeBack frees the key of an action its handler took back after the commit (action.Undone)
// and refused, and returns all it spent: a retry runs it anew. The line of the journal stays.
func (h *handlers) addonTakeBack(ctx context.Context, op string, a *addonAction) {
	err := a.gate.Tx(ctx, func(q *db.Queries) error {
		if err := a.gate.Idempotency.Release(ctx, q, a.call.iid, a.call.key); err != nil {
			return err
		}
		return refundAll(ctx, a.gate.Budgets, q, a.allSpent())
	})
	if err != nil {
		h.d.Log.Error("addon idempotency: the key of an action taken back is not free", "op", op, "err", err)
	}
}

// writeUndone gives the handler's refusal or failure. By an event it says the same whatever the
// refusal is, so that its code tells nothing of an object the addon may not read; the admin's
// journal has the reason (§4.1, И5).
func (h *handlers) writeUndone(bg context.Context, ctx huma.Context, a *addonAction, held *heldAnswer) {
	status := held.Status()
	switch {
	case !a.byEvent:
		h.release(ctx, held, status, held.body.Bytes())
	case status >= http.StatusInternalServerError:
		_ = huma.WriteErr(h.api, ctx, http.StatusInternalServerError, "internal error")
	default:
		h.auditEventRefusal(bg, a, held.body.Bytes())
		h.addonRefuse(ctx, decisionProblem(addonauth.Decision{Code: addonauth.CodeObjectDenied, Status: http.StatusNotFound}, addonLang(ctx)), 0)
	}
}
