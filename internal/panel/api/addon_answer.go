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

// addonProjected is next with its answer held back and written as p's grant opens it. An
// operation of no scope (the addon's own, addon_api.yaml) answers by itself.
func (h *handlers) addonProjected(next func(huma.Context), p v3auth.Principal) func(huma.Context) {
	if p.Scope == "" {
		return next
	}
	return func(ctx huma.Context) {
		held := &heldAnswer{humaContext: ctx}
		next(held)
		if out, ok := h.projected(ctx, p, held.Status(), held.body.Bytes()); ok {
			h.release(ctx, held, held.Status(), out)
		}
	}
}

// projected is an answer cut down to the field classes p's grant opens under the scope of its
// call (§6.4, §9.1). A refusal goes as it is: it carries no object's data. An image or a text the
// operation documents carries no fields and goes as it is; a JSON success without a schema of its
// own, or one the projection cannot read, is the panel's failure: nothing of it goes out
// unclassed. false: the request is answered so.
func (h *handlers) projected(ctx huma.Context, p v3auth.Principal, status int, body []byte) ([]byte, bool) {
	op := ctx.Operation()
	if p.Scope == "" || !projectable(op, status, body) {
		return body, true
	}
	out, err := v3auth.NewProjector(h.api.OpenAPI().Components.Schemas).Project(p, p.Scope, v3auth.ResponseSchema(op, status), body)
	if err != nil {
		h.d.Log.Error("addon answer not projected", "op", op.OperationID, "err", err)
		_ = huma.WriteErr(h.api, ctx, http.StatusInternalServerError, "internal error")
		return nil, false
	}
	return out, true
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

// release writes to ctx an answer with the headers of held, whose status and body the middleware
// may have changed.
func (h *handlers) release(ctx huma.Context, held *heldAnswer, status int, body []byte) {
	for _, header := range held.headers {
		if header.appended {
			ctx.AppendHeader(header.name, header.value)
		} else {
			ctx.SetHeader(header.name, header.value)
		}
	}
	ctx.SetStatus(status)
	if _, err := ctx.BodyWriter().Write(body); err != nil {
		h.d.Log.Debug("addon answer not written", "op", ctx.Operation().OperationID, "err", err)
	}
}

// heldAnswer keeps what the handler answers, its headers among it, until the middleware has
// decided what of it goes out.
type heldAnswer struct {
	humaContext
	request io.Reader // the body of the request when the middleware has read it; nil: ctx's own
	headers []heldHeader
	status  int
	body    bytes.Buffer
}

type heldHeader struct {
	name, value string
	appended    bool
}

func (a *heldAnswer) BodyReader() io.Reader {
	if a.request != nil {
		return a.request
	}
	return a.humaContext.BodyReader()
}

func (a *heldAnswer) SetHeader(name, value string) {
	a.headers = append(a.headers, heldHeader{name: name, value: value})
}

func (a *heldAnswer) AppendHeader(name, value string) {
	a.headers = append(a.headers, heldHeader{name: name, value: value, appended: true})
}

func (a *heldAnswer) SetStatus(code int) { a.status = code }

func (a *heldAnswer) Status() int {
	if a.status == 0 {
		return http.StatusOK
	}
	return a.status
}

func (a *heldAnswer) BodyWriter() io.Writer { return &a.body }

// humaContext names the embedded huma.Context apart from its own Context method.
type humaContext = huma.Context
