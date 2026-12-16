package api

import (
	"net/http"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
)

// accountParam is the path parameter of /api/v1/accounts/{account}/**: the account the
// interaction must stand for (§4.7).
const accountParam = "account"

// idempotencyHeader is the key of a mutation (§6.7).
const idempotencyHeader = "Idempotency-Key"

// addonCall decides an authenticated installation's call by the operation's mark: never
// and an unmarked route answer scope_never; then the interaction, the object and
// addonauth.Decide; a mutation goes on through its idempotency key and budget, and the
// answer goes out cut down to the grant's field classes.
func (h *handlers) addonCall(ctx huma.Context, next func(huma.Context), p v3auth.Principal) {
	op := ctx.Operation()
	mark, marked := op.Metadata[addonMarkKey].(addonauth.Mark)
	if !marked || mark.Never != "" {
		h.addonRefuse(ctx, decisionProblem(addonauth.Decision{Code: addonauth.CodeScopeNever, Status: http.StatusForbidden, Value: mark.Never}, addonLang(ctx)), 0)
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
	if addonListUnfiltered(op, mark, p) {
		h.addonRefuse(ctx, decisionProblem(addonauth.Decision{Code: addonauth.CodeObjectDenied, Status: http.StatusForbidden}, addonLang(ctx)), 0)
		return
	}
	ctx = huma.WithContext(ctx, v3auth.WithPrincipal(ctx.Context(), p))
	next = h.addonProjected(next, p, mark.Scope)
	if mark.Idempotency {
		h.addonIdempotent(ctx, next, p, mark)
		return
	}
	next(ctx)
}

// addonInteraction is the live interaction of Mikan-Interaction, nil without the header
// (Decide then answers interaction_required). The account of the path must be its subject:
// another account answers 404 like one that does not exist.
func (h *handlers) addonInteraction(ctx huma.Context, p v3auth.Principal) (*v3auth.Interaction, error) {
	token := strings.TrimSpace(ctx.Header(v3auth.InteractionHeader))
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
	id := ctx.Param(mark.Object.Name)
	if mark.Object.From == "query" {
		id = ctx.Query(mark.Object.Name)
	}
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
