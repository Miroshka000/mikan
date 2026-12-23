package api

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// addonListUnfiltered: the call reads or changes the objects of a scope at large (a list, an
// order, stats) while the grant opens only some of them (own, contacts, segment). No handler
// puts ObjectResolver.ListFilter into its SQL yet, so such a call is closed rather than shown
// every object (§4.7). A create (POST without an object) names no object that exists, and an
// operation made for addons that lists none by the contract (get-bot-config) shows none.
func addonListUnfiltered(op *huma.Operation, mark addonauth.Mark, p v3auth.Principal) bool {
	if mark.Object != nil || mark.Interaction || mark.Scope == "" || op.Method == http.MethodPost {
		return false
	}
	if mark.AddonOnly && mark.Lists == addonauth.ListsNone {
		return false
	}
	if len(spec.Scopes[mark.Scope].Objects) == 0 {
		return false
	}
	return !slices.Contains(p.Grant[mark.Scope].Objects, addonauth.SelectorAll)
}

// addonProjected is next with its answer held back and written cut down to the field classes
// p's grant opens under scope (§6.4, §9.1). A refusal goes as it is: it carries no object's
// data. An operation of no scope (the addon's own, addon_api.yaml) answers in full.
func (h *handlers) addonProjected(next func(huma.Context), p v3auth.Principal, scope string) func(huma.Context) {
	if scope == "" {
		return next
	}
	return func(ctx huma.Context) {
		held := &heldAnswer{humaContext: ctx}
		next(held)
		h.writeProjected(ctx, held, p, scope)
	}
}

// writeProjected writes the held answer. An image or a text the operation documents carries
// no fields and goes as it is; a JSON success without a schema of its own, or one the
// projection cannot read, is the panel's failure: nothing of it goes out unclassed.
func (h *handlers) writeProjected(ctx huma.Context, held *heldAnswer, p v3auth.Principal, scope string) {
	status, body := held.Status(), held.body.Bytes()
	if !projectable(ctx.Operation(), status, body) {
		ctx.SetStatus(status)
		h.writeAnswer(ctx, body)
		return
	}
	schemas := h.api.OpenAPI().Components.Schemas
	out, err := v3auth.NewProjector(schemas).Project(p, scope, v3auth.ResponseSchema(ctx.Operation(), status), body)
	if err != nil {
		h.d.Log.Error("addon answer not projected", "op", ctx.Operation().OperationID, "err", err)
		_ = huma.WriteErr(h.api, ctx, http.StatusInternalServerError, "internal error")
		return
	}
	ctx.SetStatus(status)
	h.writeAnswer(ctx, out)
}

// projectable: the answer is a success with a body the operation does not document as an
// image, a file or a text.
func projectable(op *huma.Operation, status int, body []byte) bool {
	if status < http.StatusOK || status >= http.StatusMultipleChoices || len(bytes.TrimSpace(body)) == 0 {
		return false
	}
	return !answersAsIs(op, status)
}

// answersAsIs: op documents its answer with status as a body that is not JSON (an image, a
// file, a text). Such a body has no fields to cut and reaches the addon in full, so the scope
// of op reads (TestAddonAnswersReadByTheirScope holds spec.ScopeReads to it).
func answersAsIs(op *huma.Operation, status int) bool {
	resp, ok := op.Responses[strconv.Itoa(status)]
	if !ok || resp == nil || len(resp.Content) == 0 {
		return false
	}
	_, json := resp.Content["application/json"]
	return !json
}

func (h *handlers) writeAnswer(ctx huma.Context, body []byte) {
	if _, err := ctx.BodyWriter().Write(body); err != nil {
		h.d.Log.Debug("addon answer not written", "op", ctx.Operation().OperationID, "err", err)
	}
}

// heldAnswer keeps what the handler answers until it is projected.
type heldAnswer struct {
	humaContext
	status int
	body   bytes.Buffer
}

func (a *heldAnswer) SetStatus(code int) { a.status = code }

func (a *heldAnswer) Status() int {
	if a.status == 0 {
		return http.StatusOK
	}
	return a.status
}

func (a *heldAnswer) BodyWriter() io.Writer { return &a.body }
