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

// budgetWindows are the windows of budgets.yaml the panel counts in the database; 1s (rps,
// mutations) is the rate limiter's, in memory.
var budgetWindows = map[string]time.Duration{"1m": time.Minute, "1h": time.Hour, "1d": 24 * time.Hour}

// budgetExhausted aborts the transaction of the spending: the budget and when its window ends.
type budgetExhausted struct {
	budget string
	end    time.Time
}

func (e *budgetExhausted) Error() string { return "budget exhausted: " + e.budget }

// addonIdempotent runs a mutation once per Idempotency-Key (§6.7) and spends its budgets
// (§4.6). The handlers open their own transactions (Store.Tx in 65 places of the package and
// more in domain), so the key's check and the spending run in one short transaction before
// the action and the answer is kept in another after it. The cost: an action that fails or
// a panel that stops between the two has spent the budget without the effect, and a 5xx is
// not kept, so its retry runs and spends again. A budget is never passed: the spending is
// the conditional UPDATE of BudgetStore.
func (h *handlers) addonIdempotent(ctx huma.Context, next func(huma.Context), p v3auth.Principal, mark addonauth.Mark) {
	// What a call of a body budget spends (days, bytes, money) is the operation's own
	// reckoning, which no handler gives yet: closed rather than free.
	if len(mark.Budget) > 0 {
		h.addonRefuse(ctx, decisionProblem(addonauth.Decision{Code: addonauth.CodeScopeDenied, Status: http.StatusForbidden, Value: mark.Scope}, addonLang(ctx)), 0)
		return
	}
	body, err := io.ReadAll(io.LimitReader(ctx.BodyReader(), addonBodyMax+1))
	if err != nil || len(body) > addonBodyMax {
		_ = huma.WriteErr(h.api, ctx, http.StatusRequestEntityTooLarge, "body_too_large")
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
	if done := h.addonBeforeAction(ctx, p, mark.Scope, call); done {
		return
	}
	rec := &answerRecorder{humaContext: ctx, body: bytes.NewReader(body)}
	next(rec)
	h.addonKeep(ctx, call, rec)
}

// keyedCall is one mutation by its key and the sha256 of its body.
type keyedCall struct{ iid, key, sha string }

// addonBeforeAction replays the key's kept answer or spends the call's budgets; true: the
// request is answered.
func (h *handlers) addonBeforeAction(ctx huma.Context, p v3auth.Principal, scope string, call keyedCall) bool {
	gate, now := h.d.AddonGate, h.d.Now()
	var kept v3auth.IdempotencyRecord
	var found bool
	err := gate.Tx(ctx.Context(), func(q *db.Queries) error {
		var err error
		if kept, found, err = gate.Idempotency.Stored(ctx.Context(), q, call.iid, call.key, now); err != nil || found {
			return err
		}
		return spendBudgets(ctx.Context(), gate.Budgets, q, addonSpends(p, scope, now))
	})
	var exhausted *budgetExhausted
	switch {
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
		return false
	}
	return true
}

func spendBudgets(ctx context.Context, budgets v3auth.BudgetStore, q *db.Queries, spends []v3auth.BudgetSpend) error {
	for _, s := range spends {
		ok, err := budgets.Spend(ctx, q, s)
		if err != nil {
			return fmt.Errorf("spend %s: %w", s.Budget, err)
		}
		if !ok {
			return &budgetExhausted{budget: s.Budget, end: s.WindowStart.Add(budgetWindows[spec.Budgets[s.Budget].Window])}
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
	"transfer_requests", "identity_links", "messages", "events", "intents", "job_runs"}

// addonSpends are the windowed counters of scope that bind p's tier, one unit a call. The
// limit is the grant's: a budget it leaves at zero is closed, as Decide reads it.
func addonSpends(p v3auth.Principal, scope string, now time.Time) []v3auth.BudgetSpend {
	var out []v3auth.BudgetSpend
	for _, limit := range spec.Scopes[scope].Limits {
		if len(limit.Tiers) > 0 && !slices.Contains(limit.Tiers, spec.Tier(p.Tier)) {
			continue
		}
		b := spec.Budgets[limit.Name]
		window, counted := budgetWindows[b.Window]
		if !counted || b.Kind != "" || !slices.Contains(callUnits, b.Unit) {
			continue
		}
		out = append(out, v3auth.BudgetSpend{IID: p.IID, Budget: limit.Name, WindowStart: now.UTC().Truncate(window),
			Amount: 1, Limit: p.Grant[scope].Limits[limit.Name]})
	}
	return out
}

// replay writes the answer kept for the key.
func replay(ctx huma.Context, kept v3auth.IdempotencyRecord) {
	ct := "application/json"
	if kept.Status >= http.StatusBadRequest {
		ct = "application/problem+json"
	}
	ctx.SetHeader("Content-Type", ct)
	ctx.SetStatus(kept.Status)
	_, _ = ctx.BodyWriter().Write(kept.Body)
}

// addonKeep keeps the action's answer for its key. A 5xx is not kept: the action may not
// have happened. The request's context may be gone with the client; the answer of an
// action that happened is kept all the same.
func (h *handlers) addonKeep(ctx huma.Context, call keyedCall, rec *answerRecorder) {
	status := rec.Status()
	if status >= http.StatusInternalServerError || rec.overflow {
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
