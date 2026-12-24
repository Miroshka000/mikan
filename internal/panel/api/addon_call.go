package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// accountParam is the path parameter of /api/v1/accounts/{account}/**: the account the
// interaction must stand for (§4.7).
const accountParam = v3auth.AccountHandleParam

// idempotencyHeader is the key of a mutation (§6.7).
const idempotencyHeader = "Idempotency-Key"

// idempotencyKeyMax is the longest key the panel keeps, in bytes (§6.7).
const idempotencyKeyMax = 255

// addonCall decides an authenticated installation's call by the operation's mark: never
// and an unmarked route answer scope_never, a key the panel cannot keep idempotency_required;
// then the interaction, the object and addonauth.Decide, before the body and again after one that
// came late, and under the scopes of the fields the body sets (addonByBody); a list gets what the
// grant opens of it for its handler (withListFilter); a mutation goes on through its idempotency key
// and budget (addonIdempotent), and the answer goes out cut down to the grant's field classes.
func (h *handlers) addonCall(ctx huma.Context, next func(huma.Context), p v3auth.Principal) {
	mark, marked := ctx.Operation().Metadata[addonMarkKey].(addonauth.Mark)
	if refusal := upfrontRefusal(ctx, mark, marked); refusal != nil {
		h.addonRefuse(ctx, refusal, 0)
		return
	}
	in, ok := h.addonAdmitted(ctx, p, mark, nil)
	if !ok {
		return
	}
	body, ok := h.addonBody(ctx, p.IID, mark)
	if !ok {
		return
	}
	defer body.done()
	if ctx, in, ok = h.addonAsOfNow(ctx, in, mark, &body); !ok {
		return
	}
	if in, ok = h.addonByBody(ctx, in, mark, &body); !ok {
		return
	}
	ctx, err := h.withListFilter(ctx, in.p, mark)
	if err != nil {
		h.addonFail(ctx, "addon list filter", err)
		return
	}
	ctx = huma.WithContext(ctx, asAddon(ctx.Context(), in.p, nil))
	if mark.Idempotency {
		h.addonIdempotent(ctx, next, in, mark, body)
		return
	}
	h.addonProjected(next, in.p)(body.to(ctx))
}

// admission is a call its grant lets through: the installation with the interaction the call stands for,
// the scopes it was decided under and whether the event it is of opened its object. silent: no scope of
// them has objects, so the grant does not say whose object this is and the answer tells nothing of it.
type admission struct {
	p       v3auth.Principal
	scopes  []string
	byEvent bool
	silent  bool
	// answers: the call sends a subscriber what he has just asked for, so it costs no message
	// (addonAnswers).
	answers bool
}

// addonAdmitted lets a call of p through by its grant; false: the request is answered. It reads nothing
// of the body: a call its body decides goes on to addonByBody. read is the body when it is read already.
func (h *handlers) addonAdmitted(ctx huma.Context, p v3auth.Principal, mark addonauth.Mark, read *readBody) (admission, bool) {
	none := admission{}
	if mark.Interaction {
		itx, err := h.addonInteraction(ctx, p)
		if err != nil {
			h.addonFail(ctx, "addon interaction", err)
			return none, false
		}
		p.Interaction = itx
	}
	if decidedByBody(p, mark) {
		return admission{p: p}, true
	}
	req := addonRequest(ctx, p, mark.Scope)
	if err := h.addonObject(ctx, p, mark, &req); err != nil {
		h.addonFail(ctx, "addon object", err)
		return none, false
	}
	if d := addonauth.Decide(req); !d.Allowed {
		h.addonDenied(ctx, p, mark, d, read)
		return none, false
	}
	if !reckons(ctx.Operation(), mark) {
		h.addonRefuse(ctx, decisionProblem(addonauth.Decision{Code: addonauth.CodeScopeDenied, Status: http.StatusForbidden, Value: mark.Scope}, addonLang(ctx)), 0)
		return none, false
	}
	p.Scope, p.Selector = mark.Scope, readSelector(p, mark, req.Object)
	return admission{p: p, scopes: []string{mark.Scope}, byEvent: decidedByEvent(req.Object)}, true
}

// reckons: what a call of op spends is known. Of a body budget (days, bytes, money) only the handler knows
// it, and an operation whose handler does not tell is closed rather than free (addonReckons).
func reckons(op *huma.Operation, mark addonauth.Mark) bool {
	return !mark.Idempotency || len(mark.Budget) == 0 || reckonedOps[op.OperationID]
}

// addonRequest is the call of p to decide under scope, its object not looked up yet.
func addonRequest(ctx huma.Context, p v3auth.Principal, scope string) addonauth.Request {
	return addonauth.Request{Operation: ctx.Operation().OperationID, Scope: scope, Tier: p.Tier, DevMode: p.DevMode, Grant: p.Grant,
		HasInteraction: p.Interaction != nil, HasIdempotencyKey: ctx.Header(idempotencyHeader) != ""}
}

// readSelector is the selector the reads of a call let through are counted under: a call within an
// interaction names no object and reads its account.
func readSelector(p v3auth.Principal, mark addonauth.Mark, object *addonauth.ObjectMatch) addonauth.Selector {
	granted := p.Grant[mark.Scope].Objects
	if mark.Interaction && object == nil && len(granted) > 0 {
		return addonauth.SelectorSubject
	}
	return activity.SelectorOf(granted, object)
}

// addonAsOfNow is the call in admitted anew, with ctx to go on with, as its credential reads now, when the
// request has waited past inbox.FreshFor since it was read: the addon sends its body as slowly as the
// server lets it, and what the admin took away meanwhile, the grant or the installation, holds for
// what the call has yet to do (§4.9). false: the request is answered.
func (h *handlers) addonAsOfNow(ctx huma.Context, in admission, mark addonauth.Mark, body *readBody) (huma.Context, admission, bool) {
	gate := h.d.AddonGate
	caller := addonCallerOf(ctx.Context())
	if !gate.stale(caller) {
		return ctx, in, true
	}
	caller, p, err := gate.reread(ctx.Context(), caller)
	if err != nil {
		h.addonFail(ctx, "addon token", err)
		return ctx, in, false
	}
	in, ok := h.addonAdmitted(ctx, p, mark, body)
	return huma.WithValue(ctx, keyAddonCaller, caller), in, ok
}

// addonStillIn is addonAsOfNow for a handler that has read its body itself, of an operation any
// installation with a live token may call: nil, or the refusal of its credential as it reads now.
func (h *handlers) addonStillIn(ctx context.Context, lang spec.Lang) error {
	caller := addonCallerOf(ctx)
	if !h.d.AddonGate.stale(caller) {
		return nil
	}
	_, _, err := h.d.AddonGate.reread(ctx, caller)
	return localized(err, lang)
}

// addonBody is the body of the call of iid. One byte past the limit is 413 body_too_large rather than
// huma's refusal, which carries no code of errors.yaml. A body whose shape alone would cost the panel
// hundreds of MiB to refuse (bodyShapeFault) never gets to huma, and a large one waits for its turn: 429
// rate_limited when that has not come. false: the request is answered; otherwise the caller calls done.
func (h *handlers) addonBody(ctx huma.Context, iid string, mark addonauth.Mark) (readBody, bool) {
	atOnce := func(raw []byte) (readBody, bool) { return readBody{raw: raw, done: func() {}}, true }
	limit := ctx.Operation().MaxBodyBytes // huma sets it where it decodes the body
	if mark.Idempotency && (limit <= 0 || limit > addonBodyMax) {
		limit = addonBodyMax
	}
	if limit <= 0 {
		return atOnce(nil)
	}
	raw, ok := h.readAddonBody(ctx, limit)
	if !ok {
		return readBody{}, false
	}
	if fault := bodyShapeFault(h.api.OpenAPI().Components.Schemas, jsonBodySchema(ctx.Operation()), raw); fault != nil {
		_ = huma.WriteErr(h.api, ctx, http.StatusUnprocessableEntity, "validation failed", fault)
		return readBody{}, false
	}
	if len(raw) <= addonShortBodyMax {
		return atOnce(raw)
	}
	done, ok := h.d.AddonGate.bodies.take(ctx.Context(), iid)
	if !ok {
		h.addonRefuse(ctx, v3auth.RateLimitedProblem(largeBodiesLimit, addonLang(ctx)), time.Second)
		return readBody{}, false
	}
	return readBody{raw: raw, done: done}, true
}

// jsonBodySchema is the schema of the JSON body op takes, nil when it documents none.
func jsonBodySchema(op *huma.Operation) *huma.Schema {
	if op.RequestBody == nil || op.RequestBody.Content["application/json"] == nil {
		return nil
	}
	return op.RequestBody.Content["application/json"].Schema
}

// readBody is the body of a call as the middleware has read it, raw nil for an operation that reads its
// own, to a limit and a refusal of its own (put-addon-kv). A large one holds its turn (bodySlots) until
// done.
type readBody struct {
	raw  []byte
	done func()
}

// to is ctx with the body for huma to decode, ctx itself when raw is nil. huma asks for the request's
// context once it has the input decoded, to call the handler, and sets the status of a refusal once it
// is made: the turn of a large body ends there, so neither a slow handler nor a slow reader of the
// answer holds it.
func (b readBody) to(ctx huma.Context) huma.Context {
	if b.raw == nil {
		return ctx
	}
	return &bufferedBody{humaContext: ctx, body: bytes.NewReader(b.raw), decoded: b.done}
}

type bufferedBody struct {
	humaContext
	body    io.Reader
	decoded func()
}

func (r *bufferedBody) BodyReader() io.Reader { return r.body }

func (r *bufferedBody) Context() context.Context {
	r.decoded()
	return r.humaContext.Context()
}

func (r *bufferedBody) SetStatus(code int) {
	r.decoded()
	r.humaContext.SetStatus(code)
}

// upfrontRefusal is the refusal no lookup can change, nil when there is none: an operation
// never open to an addon or not marked at all, or an Idempotency-Key the panel cannot keep.
// The key is refused before anything reads it (the event of evt:, the kept answer) or spends
// a budget: one past the index's 2704 bytes would never be kept, so each retry would run the
// action again, and a byte outside ASCII fails the lookup as the panel's own 500. 255 bytes
// is far more than the SDK's evt:, upd:, item: and run: keys take.
func upfrontRefusal(ctx huma.Context, mark addonauth.Mark, marked bool) *v3auth.Problem {
	if !marked || mark.Never != "" {
		return decisionProblem(addonauth.Decision{Code: addonauth.CodeScopeNever, Status: http.StatusForbidden, Value: mark.Never}, addonLang(ctx))
	}
	if key := ctx.Header(idempotencyHeader); key != "" && !keepableKey(key) {
		p := v3auth.NewProblem(addonauth.CodeIdempotencyRequired, addonLang(ctx))
		p.Errors = []*huma.ErrorDetail{{Location: "header." + idempotencyHeader,
			Message: "must be 1 to " + strconv.Itoa(idempotencyKeyMax) + " visible ASCII characters (0x21-0x7E)"}}
		return p
	}
	return nil
}

// keepableKey: key is 1 to idempotencyKeyMax visible ASCII characters, as the SDK's evt:,
// upd:, item: and run: keys are.
func keepableKey(key string) bool {
	if key == "" || len(key) > idempotencyKeyMax {
		return false
	}
	for i := range len(key) {
		if key[i] < '!' || key[i] > '~' {
			return false
		}
	}
	return true
}

// addonInteractionToken is the itx_ the request came with, "" without one.
func addonInteractionToken(ctx huma.Context) string {
	return strings.TrimSpace(ctx.Header(v3auth.InteractionHeader))
}

// addonInteraction is the live interaction of Mikan-Interaction, nil without the header
// (Decide then answers interaction_required). The account of the path must be its subject:
// another account answers 404 like one that does not exist.
func (h *handlers) addonInteraction(ctx huma.Context, p v3auth.Principal) (*v3auth.Interaction, error) {
	token := addonInteractionToken(ctx)
	if token == "" {
		return nil, nil
	}
	itx, err := h.d.AddonGate.Tokens.Interaction(ctx.Context(), p, token)
	if err != nil {
		return nil, err
	}
	if account := ctx.Param(accountParam); account != "" && account != itx.Account {
		return nil, decisionProblem(addonauth.Decision{Code: addonauth.CodeObjectDenied, Status: http.StatusNotFound}, addonLang(ctx))
	}
	return &itx, nil
}

// addonObject fills req.Object with the selectors of req.Scope the mark's object belongs to. It is
// looked up only when the grant has the scope at all: Decide refuses the call otherwise, and
// the lookup would be a query for nothing. A missing id leaves Object nil: 404.
func (h *handlers) addonObject(ctx huma.Context, p v3auth.Principal, mark addonauth.Mark, req *addonauth.Request) error {
	if mark.Object == nil {
		return nil
	}
	if _, granted := p.Grant[req.Scope]; !granted {
		return nil
	}
	id := objectID(ctx, *mark.Object)
	if id == "" {
		return nil
	}
	q := v3auth.ObjectQuery{Scope: req.Scope, Ref: *mark.Object, ID: id}
	if key := ctx.Header(idempotencyHeader); strings.HasPrefix(key, v3auth.EventKeyPrefix) {
		q.EventKey = key
	}
	match, err := h.d.AddonGate.Objects.Match(ctx.Context(), p, q)
	if err != nil {
		return err
	}
	req.Object = &match
	return nil
}
