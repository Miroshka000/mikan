package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/support"
)

// addonRequest is the addon listener's branch of the middleware (spec §5.2, §5.3): only a
// session token mat_ gets in; the admin's credentials answer admin_credential_refused, and
// the admin's cookie is never looked up. The client is the socket's address alone, as
// X-Forwarded-For from the bridge is whatever the addon wrote in it.
func (h *handlers) addonRequest(ctx huma.Context, next func(huma.Context)) {
	peer := socketAddr(ctx.RemoteAddr())
	ctx = huma.WithValue(ctx, keyClient, client{IP: peer.String(), UserAgent: ctx.Header("User-Agent")})
	if takesBootstrap(ctx) {
		next(ctx)
		return
	}
	token, refused := addonCredential(ctx)
	if refused != "" {
		h.addonRefuse(ctx, v3auth.NewProblem(refused, addonLang(ctx)), 0)
		return
	}
	if h.d.AddonGate == nil {
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeUnauthorized, addonLang(ctx)), 0)
		return
	}
	p, err := h.d.AddonGate.Tokens.Authenticate(ctx.Context(), token, peer)
	if err != nil {
		h.addonFail(ctx, "addon token", err)
		return
	}
	if limit, wait := h.d.AddonGate.Limits.Allow(p.IID, p.Epoch, mutates(ctx.Operation().Method), h.d.Now()); limit != "" {
		refusal := v3auth.NewProblem(addonauth.CodeRateLimited, addonLang(ctx))
		refusal.Errors = []*huma.ErrorDetail{{Message: string(addonauth.CodeRateLimited), Value: limit}}
		h.addonRefuse(ctx, refusal, wait)
		return
	}
	h.addonCall(ctx, next, p)
}

// addonCredential is the mat_ the request came with, or the code it is refused with.
// Bootstrap mab_ is create-addon-session's alone (addonRequest lets it through).
func addonCredential(ctx huma.Context) (string, addonauth.Code) {
	if _, err := huma.ReadCookie(ctx, auth.CookieName); err == nil {
		return "", addonauth.CodeAdminCredentialRefused
	}
	token, bearer := strings.CutPrefix(ctx.Header("Authorization"), v3auth.AccessScheme)
	token = strings.TrimSpace(token)
	switch {
	case bearer && (strings.HasPrefix(token, apiKeyPrefix) || strings.HasPrefix(token, support.TokenPrefix)):
		return "", addonauth.CodeAdminCredentialRefused
	case bearer && strings.HasPrefix(token, v3auth.AccessPrefix) && len(token) == len(v3auth.AccessPrefix)+v3auth.TokenChars:
		return token, ""
	default:
		return "", addonauth.CodeUnauthorized
	}
}

// takesBootstrap: the request is the handshake with a bootstrap, which its handler checks
// itself; anything else on that operation goes the way of every other (§12.2).
func takesBootstrap(ctx huma.Context) bool {
	return ctx.Operation().OperationID == addonSessionOp && strings.HasPrefix(ctx.Header("Authorization"), v3auth.BootstrapScheme)
}

// addonOnMainListener refuses on the main listener what belongs to the addon listener: an
// addon's token before any lookup, and an addon-only operation whoever calls it, the admin's
// session too (§5.3). true: the request is answered.
func (h *handlers) addonOnMainListener(ctx huma.Context) bool {
	mark, _ := ctx.Operation().Metadata[addonMarkKey].(addonauth.Mark)
	if !mark.AddonOnly && !isAddonToken(ctx.Header("Authorization")) {
		return false
	}
	h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeWrongListener, addonLang(ctx)), 0)
	return true
}

// isAddonToken: the credential is an addon's (mab_, mat_, <n>:mbt_), which the main listener
// answers with wrong_listener before any lookup (§5.3).
func isAddonToken(authorization string) bool {
	if strings.HasPrefix(authorization, v3auth.BootstrapScheme) {
		return true
	}
	token := strings.TrimSpace(strings.TrimPrefix(authorization, v3auth.AccessScheme))
	return strings.HasPrefix(token, v3auth.AccessPrefix) || strings.HasPrefix(token, v3auth.BootstrapPrefix) ||
		strings.Contains(token, v3auth.BotTokenMarker)
}

// socketAddr is the peer of the connection; the zero address when it is no IP (a local
// socket), which matches no installation.
func socketAddr(remote string) netip.Addr {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// addonLang is the language of the hint: Russian when the addon asks for it first.
func addonLang(ctx huma.Context) spec.Lang {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ctx.Header("Accept-Language"))), string(spec.LangRu)) {
		return spec.LangRu
	}
	return spec.LangEn
}

// addonFail answers an error of the addon services: a *Problem as it is, anything else is
// the panel's own failure.
func (h *handlers) addonFail(ctx huma.Context, what string, err error) {
	var p *v3auth.Problem
	if errors.As(err, &p) {
		h.addonRefuse(ctx, p, 0)
		return
	}
	h.d.Log.Error(what, "op", ctx.Operation().OperationID, "err", err)
	_ = huma.WriteErr(h.api, ctx, http.StatusInternalServerError, "internal error")
}

// addonRefuse writes the RFC 9457 answer; wait > 0 adds Retry-After in whole seconds.
func (h *handlers) addonRefuse(ctx huma.Context, p *v3auth.Problem, wait time.Duration) {
	if wait > 0 {
		ctx.SetHeader("Retry-After", retryAfter(wait))
	}
	ctx.SetHeader("Content-Type", "application/problem+json")
	ctx.SetStatus(p.Status)
	if err := json.NewEncoder(ctx.BodyWriter()).Encode(p); err != nil {
		h.d.Log.Debug("addon refusal not written", "err", err)
	}
}

// retryAfter is wait as Retry-After gives it: in whole seconds, rounded up, at least one.
func retryAfter(wait time.Duration) string {
	return strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second)))
}

// decisionProblem is the Problem of Decide's answer: its status (404 for an object out of reach)
// and errors[0].value with the scope, the never reason or the budget.
func decisionProblem(d addonauth.Decision, lang spec.Lang) *v3auth.Problem {
	p := v3auth.NewProblem(d.Code, lang)
	p.Status, p.Title = d.Status, http.StatusText(d.Status)
	if d.Value != "" {
		location := "scope"
		if d.Code == addonauth.CodeBudgetExhausted {
			location = "budget"
		}
		p.Errors = []*huma.ErrorDetail{{Location: location, Message: string(d.Code), Value: d.Value}}
	}
	return p
}
