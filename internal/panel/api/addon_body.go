package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
)

// addonBodyMax bounds what an addon sends in one request (§6.5).
const addonBodyMax = 1 << 20

// panelKeyMax is the longest name of a field in a large body to an operation of the panel's, in
// bytes. huma repeats the path of a value in each of its errors: under a name of half a MiB a
// hundred thousand wrong values would take tens of GiB. The panel's own names are far shorter; what
// an addon keeps or answers by its own operations may have any.
const panelKeyMax = 1 << 10

// addonBody is the body of an addon's request, read by the middleware. A large one holds its turn
// (bodySlots) until done.
type addonBody struct {
	raw  []byte
	done func()
}

// to is ctx with the body for huma to decode. huma asks for the request's context once it has the
// input decoded, to call the handler, and sets the status of a refusal once it is made: the turn of
// a large body ends there, so neither a slow handler nor a slow reader of the answer holds it.
func (b addonBody) to(ctx huma.Context) huma.Context {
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

// addonBodyThen is next with the body of iid's request read when huma decodes the operation's body
// (it sets MaxBodyBytes then): one byte past the operation's limit is 413 body_too_large, as for a
// mutation with a key (addonIdempotent), rather than huma's refusal, which carries no code of
// errors.yaml. An operation that reads its body itself, to a limit and a refusal of its own
// (put-addon-kv), goes as it is.
func (h *handlers) addonBodyThen(ctx huma.Context, next func(huma.Context), iid string) {
	limit := ctx.Operation().MaxBodyBytes
	if limit <= 0 {
		next(ctx)
		return
	}
	body, ok := h.readAddonBody(ctx, iid, limit)
	if !ok {
		return
	}
	defer body.done()
	next(body.to(ctx))
}

// readAddonBody reads the body of a request of iid's, no more than limit, and waits for its turn when
// it is large: one byte past the limit is answered 413 body_too_large, a body that could not be read
// 400, one whose turn has not come 429 rate_limited. false: the request is answered; otherwise the
// caller calls done.
func (h *handlers) readAddonBody(ctx huma.Context, iid string, limit int64) (addonBody, bool) {
	raw, err := io.ReadAll(io.LimitReader(ctx.BodyReader(), limit+1))
	switch {
	case err != nil:
		h.d.Log.Debug("addon body not read", "op", ctx.Operation().OperationID, "err", err)
		_ = huma.WriteErr(h.api, ctx, http.StatusBadRequest, "the body could not be read")
		return addonBody{}, false
	case int64(len(raw)) > limit:
		_ = huma.WriteErr(h.api, ctx, http.StatusRequestEntityTooLarge, "body_too_large")
		return addonBody{}, false
	case len(raw) <= addonSmallBody:
		return addonBody{raw: raw, done: func() {}}, true
	}
	if mark, _ := ctx.Operation().Metadata[addonMarkKey].(addonauth.Mark); !mark.AddonOnly && hasLongKey(raw) {
		_ = huma.WriteErr(h.api, ctx, http.StatusUnprocessableEntity, "validation failed",
			&huma.ErrorDetail{Location: "body", Message: "the name of a field is longer than " + strconv.Itoa(panelKeyMax) + " bytes"})
		return addonBody{}, false
	}
	done, ok := h.d.AddonGate.bodies.take(ctx.Context(), iid)
	if !ok {
		h.addonRefuse(ctx, v3auth.RateLimitedProblem(largeBodiesLimit, addonLang(ctx)), time.Second)
		return addonBody{}, false
	}
	return addonBody{raw: raw, done: done}, true
}

// hasLongKey: a name of an object of the JSON raw is longer than panelKeyMax as it is written. It
// takes no memory of its own; what is no JSON the decoder refuses.
func hasLongKey(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '"' {
			continue
		}
		start := i + 1
		for i = start; i < len(raw) && raw[i] != '"'; i++ {
			if raw[i] == '\\' {
				i++
			}
		}
		if i-start > panelKeyMax && i < len(raw) && bytes.HasPrefix(bytes.TrimLeft(raw[i+1:], " \t\r\n"), []byte(":")) {
			return true
		}
	}
	return false
}
