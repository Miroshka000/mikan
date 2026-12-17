package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// addonSessionOp is the handshake (spec §5.2, §12.2): the one operation that takes the
// bootstrap mab_ rather than a session token, which its handler checks itself.
const addonSessionOp = "create-addon-session"

// addonAPIVersions are the versions of the addon API this panel serves (§14.1), from the
// contract's features.yaml.
var addonAPIVersions = spec.AddonAPIVersions

// addonInboxMaxWait is the longest wait of a long poll of the inbox the panel holds (§12.3).
const addonInboxMaxWait = 25 * time.Second

type addonSessionInput struct {
	Body struct {
		_        struct{} `additionalProperties:"true"`
		SDK      string   `json:"sdk" maxLength:"64" doc:"SDK и его версия, для журнала"`
		AddonAPI []string `json:"addon_api" minItems:"1" maxItems:"16" doc:"версии API аддонов, которые понимает SDK"`
		Ref      string   `json:"ref,omitempty" maxLength:"128" doc:"publisher/name из манифеста; расхождение с установкой пишется в журнал"`
		Version  string   `json:"version,omitempty" maxLength:"64"`
	}
	// What Resolve takes from the request itself: the address is the socket's, never
	// X-Forwarded-For (§5.2).
	bootstrap string
	peer      netip.Addr
	lang      spec.Lang
}

func (in *addonSessionInput) Resolve(ctx huma.Context) []error {
	in.bootstrap, _ = strings.CutPrefix(ctx.Header("Authorization"), v3auth.BootstrapScheme)
	in.peer = socketAddr(ctx.RemoteAddr())
	in.lang = addonLang(ctx)
	return nil
}

type addonSessionAddon struct {
	IID     string `json:"iid"`
	Ref     string `json:"ref"`
	Version string `json:"version"`
	Epoch   int64  `json:"epoch"`
}

type addonSessionInbox struct {
	MaxWaitMS int64 `json:"max_wait_ms"`
}

type addonSessionOutput struct {
	Body struct {
		Token     string            `json:"token" doc:"mat_…, показывается один раз"`
		ExpiresIn int64             `json:"expires_in" doc:"секунд до истечения токена"`
		AddonAPI  string            `json:"addon_api" doc:"старшая общая версия API аддонов"`
		Addon     addonSessionAddon `json:"addon"`
		Inbox     addonSessionInbox `json:"inbox"`
	}
}

func (h *handlers) registerAddonSession() {
	huma.Register(h.api, huma.Operation{OperationID: addonSessionOp, Method: http.MethodPost, Path: "/api/v1/addon/session",
		Summary: "Рукопожатие аддона",
		Description: "Только на слушателе аддонов: `Authorization: Bootstrap mab_…` меняется на токен `mat_…` на 15 минут. " +
			"Живых токенов у установки в одной эпохе не больше двух: третий гасит самый старый. " +
			"Отказы: 401 `bootstrap_invalid`, 403 `not_approved`, `grant_suspended`, `grant_digest`, 409 `epoch_stale`, 426 `api_unsupported`, 429 `rate_limited`.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}}, h.createAddonSession)
}

func (h *handlers) createAddonSession(ctx context.Context, in *addonSessionInput) (*addonSessionOutput, error) {
	// The middleware answers wrong_listener on the main listener; this holds whatever
	// middleware a test or a later change puts in front.
	if !v3auth.OnAddonListener(ctx) {
		return nil, v3auth.NewProblem(addonauth.CodeWrongListener, in.lang)
	}
	version, ok := commonAddonAPI(in.Body.AddonAPI)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeAPIUnsupported, in.lang)
	}
	if h.d.AddonGate == nil {
		return nil, v3auth.NewProblem(addonauth.CodeBootstrapInvalid, in.lang)
	}
	s, err := h.d.AddonGate.Tokens.Exchange(ctx, in.bootstrap, in.peer)
	if err != nil {
		return nil, localized(err, in.lang)
	}
	h.auditAddonSession(v3auth.WithPrincipal(ctx, s.Principal), s.Principal, in)
	out := &addonSessionOutput{}
	out.Body.Token = s.Token
	out.Body.ExpiresIn = int64(v3auth.AccessTTL / time.Second)
	out.Body.AddonAPI = version
	out.Body.Addon = addonSessionAddon{IID: s.Principal.IID, Ref: s.Principal.Ref, Version: s.Principal.Version, Epoch: s.Principal.Epoch}
	out.Body.Inbox.MaxWaitMS = addonInboxMaxWait.Milliseconds()
	return out, nil
}

// auditAddonSession writes the session into the journal: what the SDK said of itself, and
// what it claimed when that is not the installation (§12.2: the rights come from the grant).
func (h *handlers) auditAddonSession(ctx context.Context, p v3auth.Principal, in *addonSessionInput) {
	details := map[string]any{"sdk": in.Body.SDK, "epoch": p.Epoch, "grant_rev": p.GrantRev}
	if in.Body.Ref != "" && in.Body.Ref != p.Ref {
		details["claimed_ref"] = in.Body.Ref
	}
	if in.Body.Version != "" && in.Body.Version != p.Version {
		details["claimed_version"] = in.Body.Version
	}
	h.audit(ctx, 0, "addon.session", "addon", p.IID, details)
}

// commonAddonAPI is the newest version both the panel and the SDK speak.
func commonAddonAPI(wanted []string) (string, bool) {
	for _, v := range slices.Backward(addonAPIVersions) {
		if slices.Contains(wanted, v) {
			return v, true
		}
	}
	return "", false
}

// localized is err with a refusal's hint in lang; the token service refuses in English.
func localized(err error, lang spec.Lang) error {
	var p *v3auth.Problem
	if errors.As(err, &p) {
		p.SetLang(lang)
	}
	return err
}
