package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// The handshake of an addon (spec §5.2, §12.2): its bootstrap for a session token, and all it has
// to know of the panel to begin: the version of the API and the capabilities both sides have, what
// the admin approved, its rate, the lanes of its inbox and whether the panel has its pages. What
// the SDK says of itself decides nothing but the version and the capabilities: the rights are the
// grant's, and a claim that is not the installation's goes to the journal. The panel keeps the
// session, or the code it refused one with, for the admin's card (v3store.Runtimes).

// addonSessionOp is the handshake: the one operation that takes the bootstrap mab_ rather than a
// session token, which its handler checks itself.
const addonSessionOp = "create-addon-session"

// addonWordMax is the longest an SDK may say of itself in one field of the handshake, in characters.
const addonWordMax = 128

type addonSessionInput struct {
	Body struct {
		_        struct{} `additionalProperties:"true"`
		SDK      string   `json:"sdk" maxLength:"64" doc:"SDK и его версия, например go/1.0.0: админ видит их на карточке аддона"`
		AddonAPI []string `json:"addon_api" minItems:"1" maxItems:"64" maxLength:"16" doc:"Версии API аддонов, которые понимает SDK"`
		Ref      string   `json:"ref,omitempty" maxLength:"128" doc:"publisher/name из манифеста; расхождение с установкой пишется в журнал"`
		Version  string   `json:"version,omitempty" maxLength:"64" doc:"Версия из манифеста; расхождение с установкой пишется в журнал"`
		UIBundle string   `json:"ui_bundle,omitempty" maxLength:"128" doc:"sha256 бандла страниц, который несёт аддон; расхождение с манифестом пишется в журнал"`
		Features []string `json:"features,omitempty" maxItems:"128" maxLength:"64" doc:"Возможности SDK; незнакомые панель пропускает"`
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

type addonSessionScope struct {
	Scope   string                        `json:"scope"`
	Objects string                        `json:"objects,omitempty" doc:"Селектор: чьи объекты открывает область; нет поля — у области объектов нет"`
	Fields  []addonauth.FieldClass        `json:"fields,omitempty" doc:"Классы полей сверх базового: pii, credential"`
	Limits  map[string]int64              `json:"limits,omitempty" doc:"Числовые бюджеты области"`
	Lists   map[string][]int64            `json:"lists,omitempty" doc:"Бюджеты-списки: tariffs — тарифы, на которых аддон создаёт подписки"`
	Ranges  map[string]v3auth.PriceRanges `json:"ranges,omitempty" doc:"Границы цен по валютам, в минимальных единицах"`
}

type addonSessionContacts struct {
	WindowDays int `json:"window_days" doc:"За сколько дней назад обращение к аддону делает аккаунт его контактом"`
}

type addonSessionInactive struct {
	Point  string `json:"point,omitempty" doc:"Вклад из contributes"`
	Scope  string `json:"scope,omitempty" doc:"Область"`
	Reason string `json:"reason" doc:"phase — фаза ещё не открыта, unsupported — панель этого не знает"`
}

type addonSessionGrant struct {
	Rev            int64                  `json:"rev" doc:"Растёт с каждым изменением прав"`
	State          string                 `json:"state"`
	Scopes         []addonSessionScope    `json:"scopes" doc:"Одобренные области с выбором админа"`
	Contacts       addonSessionContacts   `json:"contacts"`
	DeniedOptional []string               `json:"denied_optional" doc:"Необязательные области, которые админ не дал"`
	Inactive       []addonSessionInactive `json:"inactive" doc:"Вклады и области, которые панель приняла и не включила"`
}

type addonSessionLimits struct {
	RPS            int `json:"rps" doc:"Запросов в секунду. У держателя бота — потолок вместе с прокси Bot API"`
	Mutations      int `json:"mutations" doc:"Из них изменяющих"`
	PerInteraction int `json:"per_interaction,omitempty" doc:"Только у держателя бота: сколько вызовов API и прокси даёт один апдейт или уведомление. Они не тратят обычную частоту, остальные идут по ней"`
}

type addonSessionInbox struct {
	Lanes     []string `json:"lanes" doc:"Полосы очереди, выданные установке"`
	MaxWaitMS int64    `json:"max_wait_ms"`
}

type addonSessionBundle struct {
	Have bool `json:"have" doc:"false — панели нужен бандл страниц: PUT /api/v1/addon/ui/bundle"`
}

type addonSessionDeprecation struct {
	What   string `json:"what"`
	Sunset string `json:"sunset" doc:"Дата, после которой это уйдёт"`
}

type addonSessionOutput struct {
	Body struct {
		Token        string                    `json:"token" doc:"mat_…, показывается один раз"`
		ExpiresIn    int64                     `json:"expires_in" doc:"секунд до истечения токена"`
		AddonAPI     string                    `json:"addon_api" doc:"старшая общая версия API аддонов"`
		Addon        addonSessionAddon         `json:"addon"`
		Features     []string                  `json:"features" doc:"Возможности, которые есть и у панели, и у SDK"`
		Grant        addonSessionGrant         `json:"grant"`
		Limits       addonSessionLimits        `json:"limits"`
		Inbox        addonSessionInbox         `json:"inbox"`
		UIBundle     *addonSessionBundle       `json:"ui_bundle,omitempty" doc:"Есть, только если у манифеста есть contributes.ui"`
		Deprecations []addonSessionDeprecation `json:"deprecations" doc:"Что из того, чем пользуется аддон, устарело"`
	}
}

func (h *handlers) registerAddonSession() {
	huma.Register(h.api, huma.Operation{OperationID: addonSessionOp, Method: http.MethodPost, Path: "/api/v1/addon/session",
		Summary: "Рукопожатие аддона",
		Description: "Только на слушателе аддонов: `Authorization: Bootstrap mab_…` меняется на токен `mat_…` на 15 минут. " +
			"Живых токенов у установки в одной эпохе не больше двух: третий гасит самый старый. " +
			"Отказы: 401 `bootstrap_invalid`, 403 `not_approved`, `grant_suspended`, `grant_digest`, 409 `epoch_stale`, 426 `api_unsupported`, 429 `rate_limited`. " +
			"Код отказа самой установке админ видит на её карточке. Тело — до 16 КиБ, больше — 413 `body_too_large`.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}, MaxBodyBytes: addonShortBodyMax}, h.createAddonSession)
}

func (h *handlers) createAddonSession(ctx context.Context, in *addonSessionInput) (*addonSessionOutput, error) {
	// The middleware answers wrong_listener on the main listener; this holds whatever
	// middleware a test or a later change puts in front.
	if !v3auth.OnAddonListener(ctx) {
		return nil, v3auth.NewProblem(addonauth.CodeWrongListener, in.lang)
	}
	if h.d.AddonGate == nil {
		return nil, v3auth.NewProblem(addonauth.CodeBootstrapInvalid, in.lang)
	}
	version, s, err := h.exchangeBootstrap(ctx, in)
	if err != nil {
		h.noteRefusedSession(ctx, err)
		return nil, localized(err, in.lang)
	}
	p := s.Principal
	agreed, own := addonFeatures(in.Body.Features)
	lanes := inbox.GrantedLanes(p)
	kept := v3auth.RuntimeSession{At: h.d.Now(), Epoch: p.Epoch, SDK: addonWord(in.Body.SDK), Features: slices.Concat(agreed, own), Lanes: lanes, GrantRev: p.GrantRev}
	// The report of the addon, its health and what it is told of its grant go by the session kept.
	if err := h.keepAddonSession(ctx, p, in, kept); err != nil {
		return nil, err
	}
	out := &addonSessionOutput{}
	out.Body.Token = s.Token
	out.Body.ExpiresIn = int64(v3auth.AccessTTL / time.Second)
	out.Body.AddonAPI = version
	out.Body.Addon = addonSessionAddon{IID: p.IID, Ref: p.Ref, Version: p.Version, Epoch: p.Epoch}
	out.Body.Features = agreed
	out.Body.Grant = sessionGrant(s.Grant)
	out.Body.Limits = sessionLimits(p)
	out.Body.Inbox = addonSessionInbox{Lanes: lanes, MaxWaitMS: spec.InboxPollWaitMaxMS}
	out.Body.UIBundle = h.sessionBundle(ctx, p)
	out.Body.Deprecations = []addonSessionDeprecation{} // nothing of the API goes yet
	return out, nil
}

// sessionLimits is the rate the SDK of p paces itself by. That of an installation that may hold the bot
// is the holder's, whether it holds the bot now or not: the admin may hand it over without a handshake.
func sessionLimits(p v3auth.Principal) addonSessionLimits {
	rates := v3auth.CallRates()
	limits := addonSessionLimits{RPS: rates.RPS, Mutations: rates.Mutations}
	if _, holds := p.Grant[scopeBotHolder]; holds {
		limits.RPS, limits.PerInteraction = v3auth.HolderRPS(), rules.Limits.CallsPerInteraction
	}
	return limits
}

// exchangeBootstrap is the session for the bootstrap of in, and the newest version of the API both
// sides speak. Without a common one there is no session, whatever the grant: the installation is
// told so, and a stranger that its bootstrap is none.
func (h *handlers) exchangeBootstrap(ctx context.Context, in *addonSessionInput) (string, v3auth.Session, error) {
	tokens := h.d.AddonGate.Tokens
	version, ok := commonAddonAPI(in.Body.AddonAPI)
	if !ok {
		return "", v3auth.Session{}, tokens.Refuse(ctx, in.bootstrap, in.peer, addonauth.CodeAPIUnsupported)
	}
	s, err := tokens.Exchange(ctx, in.bootstrap, in.peer)
	return version, s, err
}

// noteRefusedSession keeps the code of err for the admin's card when it refuses a known
// installation (v3auth.HandshakeError). The addon gets its refusal whether the note is kept or not.
func (h *handlers) noteRefusedSession(ctx context.Context, err error) {
	var refused *v3auth.HandshakeError
	if !errors.As(err, &refused) {
		return
	}
	if err := h.d.AddonGate.Runtimes.SaveRefusal(ctx, h.d.Store.Q, refused.IID, refused.Refusal.Detail, h.d.Now()); err != nil {
		logFailure(ctx, h.d.Log, "addon handshake: the refusal is not kept", err, "addon", refused.IID, "code", refused.Refusal.Detail)
	}
}

// keepAddonSession keeps the session of p and, in the same transaction, writes it into the journal
// when it is news (v3store.Runtimes.SaveSession). The SDK renews its token by the same handshake
// every ten minutes: a line for each would push what the admins did out of the journal.
func (h *handlers) keepAddonSession(ctx context.Context, p v3auth.Principal, in *addonSessionInput, kept v3auth.RuntimeSession) error {
	return h.d.Store.TxRC(ctx, func(q *db.Queries) error {
		news, err := h.d.AddonGate.Runtimes.SaveSession(ctx, q, p.IID, kept)
		if err != nil || !news {
			return err
		}
		return audit.Write(ctx, q, kept.At, audit.Entry{Action: "addon.session", TargetType: "addon", TargetID: p.IID, IP: clientOf(ctx).IP,
			Details: withAuditActor(addonSessionDetails(p, in), addonAuditActor(p))})
	})
}

// addonSessionDetails are what the SDK said of itself, and what it claimed when that is not the
// installation (§12.2: the rights come from the grant).
func addonSessionDetails(p v3auth.Principal, in *addonSessionInput) map[string]any {
	details := map[string]any{"sdk": addonWord(in.Body.SDK), "epoch": p.Epoch, "grant_rev": p.GrantRev}
	for _, claim := range []struct{ what, said, is string }{
		{"claimed_ref", in.Body.Ref, p.Ref}, {"claimed_version", in.Body.Version, p.Version}, {"claimed_ui_bundle", in.Body.UIBundle, p.UIBundle},
	} {
		if claim.said != "" && claim.said != claim.is {
			details[claim.what] = addonWord(claim.said)
		}
	}
	return details
}

// addonWord is what an SDK says of itself, fit to be shown: it comes from a foreign process.
func addonWord(s string) string { return spec.CleanLine(s, addonWordMax) }

// commonAddonAPI is the newest version both the panel and the SDK speak (§14.1).
func commonAddonAPI(wanted []string) (string, bool) {
	for _, v := range slices.Backward(spec.AddonAPIVersions) {
		if slices.Contains(wanted, v) {
			return v, true
		}
	}
	return "", false
}

// addonFeatures are, of the capabilities the SDK names, those the panel has too, which the answer
// gives (§12.2), and those the SDK has of its own by features.yaml, which the admin's card shows
// beside them. A name of neither is of a later minor, and is passed over (§14.2).
func addonFeatures(named []string) (agreed, own []string) {
	agreed = []string{}
	for _, f := range spec.PanelFeatures() {
		if slices.Contains(named, f) {
			agreed = append(agreed, f)
		}
	}
	for _, f := range slices.Sorted(maps.Keys(spec.Features)) {
		if spec.Features[f].Side == spec.FeatureOfSDK && slices.Contains(named, f) {
			own = append(own, f)
		}
	}
	return agreed, own
}

// sessionGrant is the grant in force as the addon is told of it (§12.2): each scope with what the
// admin chose for it, but the conditions of a segment, which are his alone.
func sessionGrant(g v3auth.GrantRecord) addonSessionGrant {
	out := addonSessionGrant{Rev: g.Rev, State: string(g.State), Scopes: make([]addonSessionScope, 0, len(g.Permissions)),
		Contacts: addonSessionContacts{WindowDays: g.ContactsWindowDays}, DeniedOptional: append([]string{}, g.DeniedOptional...),
		Inactive: make([]addonSessionInactive, 0, len(g.Inactive))}
	for _, scope := range slices.Sorted(maps.Keys(g.Permissions)) {
		p := g.Permissions[scope]
		told := addonSessionScope{Scope: scope, Fields: p.Fields, Limits: p.Limits, Lists: g.Allowlists[scope], Ranges: g.Ranges[scope]}
		if len(p.Objects) > 0 {
			told.Objects = string(p.Objects[0]) // a permission has one selector (§4.1)
		}
		out.Scopes = append(out.Scopes, told)
	}
	for _, in := range g.Inactive {
		out.Inactive = append(out.Inactive, addonSessionInactive(in))
	}
	return out
}

// sessionBundle tells whether the panel has the bundle of the pages of p's build, its files on disk
// included; nil for a build without pages, and where the panel keeps no bundles. One it cannot look
// for it asks for: the pages do not open then, while the rest of the addon has no need of them.
func (h *handlers) sessionBundle(ctx context.Context, p v3auth.Principal) *addonSessionBundle {
	bundles := h.d.AddonGate.UIBundles
	if p.UIBundle == "" || bundles == nil {
		return nil
	}
	have, err := bundles.Have(ctx, p.IID, p.UIBundle)
	if err != nil {
		logFailure(ctx, h.d.Log, "addon handshake: the bundle of the pages is not looked for", err, "addon", p.IID, "bundle", p.UIBundle)
	}
	return &addonSessionBundle{Have: have}
}

// localized is err with a refusal's hint in lang; the token service refuses in English.
func localized(err error, lang spec.Lang) error {
	var p *v3auth.Problem
	if errors.As(err, &p) {
		p.SetLang(lang)
	}
	return err
}
