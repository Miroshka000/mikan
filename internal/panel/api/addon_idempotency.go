package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// addonBodyMax bounds what an addon sends in one request (§6.5).
const addonBodyMax = 1 << 20

// keptAnswerMax bounds an answer kept for a key: a larger one is not kept, and a retry
// runs the action again.
const keptAnswerMax = 1 << 20

// budgetExhausted aborts the transaction of the spending: the budget and when its window ends,
// the zero time for one the admin gave none of.
type budgetExhausted struct {
	budget string
	end    time.Time
}

func (e *budgetExhausted) Error() string { return "budget exhausted: " + e.budget }

// addonIdempotent runs a mutation once per Idempotency-Key (§6.7) and spends its budgets
// (§4.6). The handlers open their own transactions (Store.Tx in 65 places of the package and
// more in domain), so the key's check and the spending run in one short transaction before
// the action and the answer is kept in another after it. A refusal (4xx) changed nothing and
// gets its units back; a 5xx or a panel that stops between the two keeps them spent, as it
// may have acted. Only a 2xx is kept, so the retry of a refusal or a 5xx runs and spends again. A budget is never
// passed: the spending is the conditional UPDATE of BudgetStore. The key is one addonCall
// let through (keepableKey).
func (h *handlers) addonIdempotent(ctx huma.Context, next func(huma.Context), p v3auth.Principal, mark addonauth.Mark) {
	// What a call of a body budget spends (days, bytes, money) is the operation's own
	// reckoning, which no handler gives yet: closed rather than free.
	if len(mark.Budget) > 0 {
		h.addonRefuse(ctx, decisionProblem(addonauth.Decision{Code: addonauth.CodeScopeDenied, Status: http.StatusForbidden, Value: mark.Scope}, addonLang(ctx)), 0)
		return
	}
	body, ok := h.readAddonBody(ctx, addonBodyMax)
	if !ok {
		return
	}
	key := ctx.Header(idempotencyHeader)
	gate := h.d.AddonGate
	if !gate.claim(p.IID, key) {
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeIdempotencyInProgress, addonLang(ctx)), 0)
		return
	}
	defer gate.release(p.IID, key)
	sum := sha256.Sum256(body)
	call := keyedCall{iid: p.IID, key: key, sha: hex.EncodeToString(sum[:])}
	spent, done := h.addonBeforeAction(ctx, p, mark.Scope, call)
	if done {
		return
	}
	outside := new(atomic.Bool)
	rec := &answerRecorder{humaContext: huma.WithValue(ctx, keyOutsideWork, outside), body: bytes.NewReader(body)}
	next(rec)
	h.addonKeep(ctx, call, rec)
	if !outside.Load() {
		h.addonRefundRefusal(ctx, rec.Status(), spent)
	}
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

// addonRefundRefusal gives back what a call spent when it was refused (4xx, huma's 422 of the
// schema included): the handler wrote nothing or rolled its transaction back. The request's
// context may be gone with the client; the refund is made all the same. A refund the database
// fails to record leaves the units spent: the journal says so.
func (h *handlers) addonRefundRefusal(ctx huma.Context, status int, spent []v3auth.BudgetSpend) {
	if status < http.StatusBadRequest || status >= http.StatusInternalServerError || len(spent) == 0 {
		return
	}
	bg := context.WithoutCancel(ctx.Context())
	gate := h.d.AddonGate
	err := gate.Tx(bg, func(q *db.Queries) error {
		for _, s := range spent {
			if err := gate.Budgets.Refund(bg, q, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.d.Log.Error("addon budget: refusal not refunded", "op", ctx.Operation().OperationID, "err", err)
	}
}

// keyedCall is one mutation by its key and the sha256 of its body.
type keyedCall struct{ iid, key, sha string }

// addonBeforeAction replays the key's kept answer or spends the call's budgets, which it
// returns; done: the request is answered.
func (h *handlers) addonBeforeAction(ctx huma.Context, p v3auth.Principal, scope string, call keyedCall) (spent []v3auth.BudgetSpend, done bool) {
	gate, now := h.d.AddonGate, h.d.Now()
	spends := addonSpends(p, scope, now)
	var kept v3auth.IdempotencyRecord
	var found bool
	err := gate.Tx(ctx.Context(), func(q *db.Queries) error {
		var err error
		if kept, found, err = gate.Idempotency.Stored(ctx.Context(), q, call.iid, call.key, now); err != nil || found {
			return err
		}
		return spendBudgets(ctx.Context(), gate.Budgets, q, spends)
	})
	var exhausted *budgetExhausted
	switch {
	case errors.As(err, &exhausted) && exhausted.end.IsZero():
		d := addonauth.Decision{Code: addonauth.CodeBudgetExhausted, Status: http.StatusForbidden, Value: exhausted.budget}
		h.addonRefuse(ctx, decisionProblem(d, addonLang(ctx)), 0)
	case errors.As(err, &exhausted):
		d := addonauth.Decision{Code: addonauth.CodeBudgetExhausted, Status: http.StatusTooManyRequests, Value: exhausted.budget}
		h.addonRefuse(ctx, decisionProblem(d, addonLang(ctx)), exhausted.end.Sub(now))
	case err != nil:
		h.addonFail(ctx, "addon idempotency", err)
	case found && kept.RequestSHA256 != call.sha:
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeIdempotencyMismatch, addonLang(ctx)), 0)
	case found:
		replay(ctx, kept)
	default:
		return spends, false
	}
	return nil, true
}

func spendBudgets(ctx context.Context, budgets v3auth.BudgetStore, q *db.Queries, spends []v3auth.BudgetSpend) error {
	for _, s := range spends {
		if s.Limit <= 0 { // no window opens it, so there is nothing to wait for (addonauth.Decide)
			return &budgetExhausted{budget: s.Budget}
		}
		ok, err := budgets.Spend(ctx, q, s)
		if err != nil {
			return fmt.Errorf("spend %s of %s: %w", s.Budget, s.Scope, err)
		}
		if !ok {
			return &budgetExhausted{budget: s.Budget, end: s.WindowStart.Add(v3auth.BudgetWindows[spec.Budgets[s.Budget].Window])}
		}
	}
	return nil
}

// callUnits are the units of the budgets a call spends one of (operations/users.yaml: the
// counters are spent a call and are not in budget). Days, bytes, tariff switches, money,
// recipients and MiB are reckoned from what the call gives, by the operations mark.Budget
// closes until their handlers reckon them: one unit a call would let a call give a month
// or a whole volume for one day or one byte.
var callUnits = []string{"actions", "changes", "subscriptions", "node_checks", "promocodes",
	"transfer_requests", "identity_links", "messages", "alerts", "events", "intents", "job_runs"}

// addonSpends are the windowed counters of scope that bind p's tier, one unit a call. The
// limit is the grant's for scope, and so is the counter: a budget it leaves at zero is
// closed, as Decide reads it.
func addonSpends(p v3auth.Principal, scope string, now time.Time) []v3auth.BudgetSpend {
	var out []v3auth.BudgetSpend
	for _, limit := range spec.Scopes[scope].Limits {
		if len(limit.Tiers) > 0 && !slices.Contains(limit.Tiers, spec.Tier(p.Tier)) {
			continue
		}
		b := spec.Budgets[limit.Name]
		window, counted := v3auth.BudgetWindows[b.Window]
		if !counted || b.Kind != "" || !slices.Contains(callUnits, b.Unit) {
			continue
		}
		out = append(out, v3auth.BudgetSpend{IID: p.IID, Scope: scope, Budget: limit.Name, WindowStart: now.UTC().Truncate(window),
			Amount: 1, Limit: p.Grant[scope].Limits[limit.Name]})
	}
	return out
}

// replay writes the answer kept for the key: a success, as addonKeep keeps no other.
func replay(ctx huma.Context, kept v3auth.IdempotencyRecord) {
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(kept.Status)
	_, _ = ctx.BodyWriter().Write(kept.Body)
}

// addonKeep keeps the answer of an action that happened (v3auth.KeptAnswer) for its key. A
// refusal changed nothing: huma's 422 of the schema comes before the handler, and a handler
// refuses before it writes or rolls its transaction back. Kept, it would hold whatever the
// request sent until the key expires, as huma's 422 repeats the value in errors[].value.
// The request's context may be gone with the client; the answer of an action that happened
// is kept all the same.
func (h *handlers) addonKeep(ctx huma.Context, call keyedCall, rec *answerRecorder) {
	status := rec.Status()
	if !v3auth.KeptAnswer(status) || rec.overflow {
		return
	}
	now := h.d.Now()
	ttl := v3auth.IdempotencyTTL
	if strings.HasPrefix(call.key, v3auth.EventKeyPrefix) {
		ttl = v3auth.EventIdempotencyTTL
	}
	kept := v3auth.IdempotencyRecord{IID: call.iid, Key: call.key, RequestSHA256: call.sha, Status: status,
		Body: rec.answer.Bytes(), CreatedAt: now, ExpiresAt: now.Add(ttl)}
	bg := context.WithoutCancel(ctx.Context())
	gate := h.d.AddonGate
	if err := gate.Tx(bg, func(q *db.Queries) error { return gate.Idempotency.Save(bg, q, kept) }); err != nil {
		h.d.Log.Error("addon idempotency: answer not kept", "op", ctx.Operation().OperationID, "err", err)
	}
}

// answerRecorder gives the handler the body read for the key's hash and copies what it
// answers, for the key.
type answerRecorder struct {
	humaContext
	body     io.Reader
	status   int
	answer   bytes.Buffer
	overflow bool
}

func (r *answerRecorder) BodyReader() io.Reader { return r.body }

func (r *answerRecorder) SetStatus(code int) {
	r.status = code
	r.humaContext.SetStatus(code)
}

func (r *answerRecorder) Status() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

func (r *answerRecorder) BodyWriter() io.Writer { return answerTee{r} }

// answerTee writes to the client and, up to keptAnswerMax, to the copy.
type answerTee struct{ r *answerRecorder }

func (t answerTee) Write(b []byte) (int, error) {
	if !t.r.overflow && t.r.answer.Len()+len(b) <= keptAnswerMax {
		t.r.answer.Write(b)
	} else {
		t.r.overflow = true
	}
	return t.r.humaContext.BodyWriter().Write(b)
}

// humaContext names the embedded huma.Context apart from its own Context method.
type humaContext = huma.Context
