package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/support"
)

// addonRequest is the addon listener's branch of the middleware (spec §5.2, §5.3): only a
// session token mat_ gets in; the admin's credentials answer admin_credential_refused, and
// the admin's cookie is never looked up. The client is the socket's address alone, as
// X-Forwarded-For from the bridge is whatever the addon wrote in it. An address the host knows
// nobody at gets no further, whatever it brings: nothing reads the database for it.
func (h *handlers) addonRequest(ctx huma.Context, next func(huma.Context)) {
	addr := socketAddr(ctx.RemoteAddr())
	ctx = huma.WithContext(ctx, store.ForAddon(ctx.Context()))
	ctx = huma.WithValue(ctx, keyClient, client{IP: addr.String(), UserAgent: ctx.Header("User-Agent")})
	from, known := h.d.AddonGate.peer(addr)
	answer := &watchedAnswer{humaContext: ctx, iid: from.IID}
	defer h.countRefusal(answer)
	ctx = answer
	if takesBootstrap(ctx) {
		answer.operation = addonSessionOp
		h.addonHandshake(ctx, next, addr)
		return
	}
	token, refused := addonCredential(ctx)
	if refused != "" {
		h.addonRefuse(ctx, v3auth.NewProblem(refused, addonLang(ctx)), 0)
		return
	}
	if !known || from.Stopped {
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeUnauthorized, addonLang(ctx)), 0)
		return
	}
	caller := addonCaller{credential: inbox.Credential{Token: token, Peer: addr}, readAt: h.d.AddonGate.readTime()}
	p, given, ok := h.addonPrincipal(ctx, caller.credential, from)
	caller.given = given
	answer.iid = cmp.Or(p.IID, from.IID)
	if !ok {
		return
	}
	answer.operation = ctx.Operation().OperationID
	if !addonWaitingOps[answer.operation] {
		slots, limit := &h.d.AddonGate.calls, addonCallsLimit
		if answer.operation == addonInvoiceOp {
			slots, limit = &h.d.AddonGate.invoices, addonInvoicesLimit
		}
		release := slots.take(ctx.Context(), p.IID)
		if release == nil {
			h.addonRefuse(ctx, v3auth.RateLimitedProblem(limit, addonLang(ctx)), addonCallRetry)
			return
		}
		defer release()
	}
	h.addonCall(huma.WithValue(ctx, keyAddonCaller, caller), next, p)
}

// addonHandshake lets a handshake through to its handler, which checks the bootstrap and counts the
// session; from an address the host knows nobody at the bootstrap is none. It is counted among the
// calls (rate: protocol), and what is no bootstrap at all is refused, before anything of the body is
// read. A stopped installation goes on: the handshake is what tells it why (§15).
func (h *handlers) addonHandshake(ctx huma.Context, next func(huma.Context), addr netip.Addr) {
	gate := h.d.AddonGate
	from, known := gate.peer(addr)
	if known {
		if limit, wait := gate.count(from, false, false, h.d.Now()); limit != "" {
			h.addonRefuse(ctx, v3auth.RateLimitedProblem(limit, addonLang(ctx)), wait)
			return
		}
	}
	if !known || !v3auth.IsBootstrap(strings.TrimPrefix(ctx.Header("Authorization"), v3auth.BootstrapScheme)) {
		h.addonRefuse(ctx, v3auth.NewProblem(addonauth.CodeBootstrapInvalid, addonLang(ctx)), 0)
		return
	}
	body, ok := h.addonBody(ctx, from.IID, addonauth.Mark{})
	if !ok {
		return
	}
	defer body.done()
	next(body.to(ctx))
}

// addonPrincipal is the installation cred is of, which came from from; false: the request is answered,
// and the installation is told once its token has named it.
// The call is counted before its token is looked up, so a token made up costs its sender a call and
// the panel no read past the rate. One of the calls an update or a notice gave the bot's holder, which
// the interaction it comes with tells, counts in no rate but the holder's (§8.2): given.
func (h *handlers) addonPrincipal(ctx huma.Context, cred inbox.Credential, from v3store.HostPeer) (p v3auth.Principal, given, ok bool) {
	gate, mutating, now := h.d.AddonGate, addonMutates(ctx.Operation()), h.d.Now()
	to := gate.given(from, addonInteractionToken(ctx))
	if limit, wait := gate.count(from, mutating, to != "", now); limit != "" {
		h.addonRefuse(ctx, v3auth.RateLimitedProblem(limit, addonLang(ctx)), wait)
		return v3auth.Principal{}, false, false
	}
	p, err := gate.Tokens.Authenticate(ctx.Context(), cred.Token, cred.Peer)
	if err != nil {
		h.addonFail(ctx, "addon token", err)
		return v3auth.Principal{}, false, false
	}
	given = to == p.IID
	if from.IID != "" {
		return p, given, true
	}
	if limit, wait := gate.count(v3store.HostPeer{IID: p.IID, Epoch: p.Epoch}, mutating, given, now); limit != "" {
		h.addonRefuse(ctx, v3auth.RateLimitedProblem(limit, addonLang(ctx)), wait)
		return p, given, false
	}
	return p, given, true
}

// BotCaller is the installation whose bot token came from remote, the address of the socket, on the Bot
// API of the bot's holder (§8.2). The refusal is a *v3auth.Problem; with rate_limited, wait is how long
// it holds. The call is counted before its token is looked up, as addonPrincipal does. One of the holder
// counts against its own rate alone: whether an update gave it, the proxy finds as it reads it
// (proxy.Usage). One of any other installation, which gets no further than a refusal, counts as any call.
// An installation the host holds stopped goes on, as a handshake does: a suspension is answered with its
// reason (§15).
func (g *AddonGate) BotCaller(ctx context.Context, remote, token string, now time.Time) (p v3auth.Principal, wait time.Duration, err error) {
	addr := socketAddr(remote)
	from, known := g.peer(addr)
	if !known {
		return p, 0, v3auth.NewProblem(addonauth.CodeUnauthorized, spec.LangEn)
	}
	refused := v3auth.Principal{IID: from.IID}
	if limit, wait := g.count(from, false, from.IID == "" || g.holds(ctx, from.IID), now); limit != "" {
		return refused, wait, v3auth.RateLimitedProblem(limit, spec.LangEn)
	}
	if p, err = g.Tokens.AuthenticateBot(ctx, token, addr); err != nil {
		return refused, 0, err
	}
	if from.IID != "" {
		return p, 0, nil
	}
	if limit, wait := g.count(v3store.HostPeer{IID: p.IID, Epoch: p.Epoch}, false, g.holds(ctx, p.IID), now); limit != "" {
		return p, wait, v3auth.RateLimitedProblem(limit, spec.LangEn)
	}
	return p, 0, nil
}

// addonCaller is the credential of an addon's request and when the panel last began to read it: a
// call goes by it for inbox.FreshFor, then it is read again (addonAsOfNow), and a poll of the inbox
// reads it again after a wait too.
type addonCaller struct {
	credential inbox.Credential
	readAt     time.Time
	// given: the call is one of those an update or a notice gave the bot's holder (AddonGate.given).
	given bool
}

func addonCallerOf(ctx context.Context) addonCaller {
	caller, _ := ctx.Value(keyAddonCaller).(addonCaller)
	return caller
}

// addonMutates: the call counts among those that change something (mutations, §6.5). A call of the
// protocol itself, such as a poll or an answer to an item, and one that changes nothing in the
// panel though it is a POST (net/fetch) count in rps alone: the contract names them (rate in
// addon_api.yaml).
func addonMutates(op *huma.Operation) bool {
	return mutates(op.Method) && !spec.ProtocolOps[op.OperationID] && !spec.ReadOps[op.OperationID]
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
// the panel's own failure, unless the addon hung up (logFailure): the token is read before its rate
// is counted, so whoever reaches the listener could fill the log with errors otherwise.
func (h *handlers) addonFail(ctx huma.Context, what string, err error) {
	var p *v3auth.Problem
	if errors.As(err, &p) {
		h.addonRefuse(ctx, p, 0)
		return
	}
	logFailure(ctx.Context(), h.d.Log, what, err, "op", ctx.Operation().OperationID)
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
