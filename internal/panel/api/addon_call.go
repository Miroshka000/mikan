package api

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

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
// then the interaction, the object and addonauth.Decide; a list gets what the grant opens of it
// for its handler (withListFilter); a mutation goes on through its
// idempotency key and budget (addonIdempotent), and the answer goes out cut down to the grant's
// field classes.
func (h *handlers) addonCall(ctx huma.Context, next func(huma.Context), p v3auth.Principal) {
	op := ctx.Operation()
	mark, marked := op.Metadata[addonMarkKey].(addonauth.Mark)
	if refusal := upfrontRefusal(ctx, mark, marked); refusal != nil {
		h.addonRefuse(ctx, refusal, 0)
		return
	}
	if mark.Interaction {
		itx, err := h.addonInteraction(ctx, p)
		if err != nil {
			h.addonFail(ctx, "addon interaction", err)
			return
		}
		p.Interaction = itx
	}
	req := addonauth.Request{Operation: op.OperationID, Tier: p.Tier, DevMode: p.DevMode, Grant: p.Grant,
		HasInteraction: p.Interaction != nil, HasIdempotencyKey: ctx.Header(idempotencyHeader) != ""}
	if err := h.addonObject(ctx, p, mark, &req); err != nil {
		h.addonFail(ctx, "addon object", err)
		return
	}
	if d := addonauth.Decide(req); !d.Allowed {
		h.addonRefuse(ctx, decisionProblem(d, addonLang(ctx)), 0)
		return
	}
	ctx, err := h.withListFilter(ctx, p, mark)
	if err != nil {
		h.addonFail(ctx, "addon list filter", err)
		return
	}
	p.Scope = mark.Scope
	ctx = huma.WithContext(ctx, asAddon(ctx.Context(), p, nil))
	if mark.Idempotency {
		h.addonIdempotent(ctx, next, p, mark, decidedByEvent(req.Object))
		return
	}
	if read, ok := h.addonBodyRead(ctx); ok {
		h.addonProjected(next, p)(read)
	}
}

// addonBodyRead is ctx with its body read when huma decodes the operation's body (it sets
// MaxBodyBytes then): one byte past the operation's limit is 413 body_too_large, as for a
// mutation with a key (addonIdempotent), rather than huma's refusal, which carries no code of
// errors.yaml. An operation that reads its body itself, to a limit and a refusal of its own
// (put-addon-kv), goes as it is. false: the request is answered.
func (h *handlers) addonBodyRead(ctx huma.Context) (huma.Context, bool) {
	limit := ctx.Operation().MaxBodyBytes
	if limit <= 0 {
		return ctx, true
	}
	body, ok := h.readAddonBody(ctx, limit)
	if !ok {
		return nil, false
	}
	return &bufferedBody{humaContext: ctx, body: bytes.NewReader(body)}, true
}

// bufferedBody is a request whose body the middleware has read already.
type bufferedBody struct {
	humaContext
	body io.Reader
}

func (r *bufferedBody) BodyReader() io.Reader { return r.body }

// upfrontRefusal is the refusal no lookup can change, nil when there is none: an operation
// never open to an addon or not marked at all, or an Idempotency-Key the panel cannot keep.
// The key is refused before anything reads it (the event of evt:, the kept answer) or spends
// a budget: one past the index's 2704 bytes would never be kept, so each retry would run the
// action again, and a byte outside ASCII fails the lookup as the panel's own 500. 255 bytes
// is far more than the SDK's evt:, itx: and job: keys take.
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
// itx: and job: keys are.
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

// addonObject fills req.Object with the selectors the mark's object belongs to. It is
// looked up only when the grant has the scope at all: Decide refuses the call otherwise, and
// the lookup would be a query for nothing. A missing id leaves Object nil: 404.
func (h *handlers) addonObject(ctx huma.Context, p v3auth.Principal, mark addonauth.Mark, req *addonauth.Request) error {
	if mark.Object == nil {
		return nil
	}
	if _, granted := p.Grant[mark.Scope]; !granted {
		return nil
	}
	id := objectID(ctx, *mark.Object)
	if id == "" {
		return nil
	}
	q := v3auth.ObjectQuery{Scope: mark.Scope, Ref: *mark.Object, ID: id}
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
