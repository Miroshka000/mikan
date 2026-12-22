package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// Requests of an addon for the optional scopes of its manifest the admin did not give (spec §4.8):
// the addon asks on the addon listener, once in 7 days a scope, and the admin answers on the card
// of the installation: gives the scope, refuses, or asks not to be asked again. He sees what he
// would give as the window of consent says it, built by the panel from the signed manifest; the
// words of the request are the addon's own.

// grantRequestsLimit names the term of the requests in a refusal (rate_limited's value): it is the
// panel's own, no budget of budgets.yaml.
const grantRequestsLimit = "grant_requests"

const grantRequestsPath = "/api/v1/addon-installs/{iid}/grant-requests"

// AddonWords is a text of an addon in the languages of the contract, as many of them as it has.
type AddonWords struct {
	Ru string `json:"ru,omitempty"`
	En string `json:"en,omitempty"`
}

// AddonAskWords are the words of a request as the addon sends them: another language is not read.
type AddonAskWords struct {
	_ struct{} `additionalProperties:"true"`
	AddonWords
}

func addonWords(t manifest.Text) AddonWords {
	return AddonWords{Ru: t[string(spec.LangRu)], En: t[string(spec.LangEn)]}
}

type addonGrantAskInput struct {
	AddonHintLang
	Body struct {
		_     struct{}      `additionalProperties:"true"`
		Scope string        `json:"scope" minLength:"1" maxLength:"64" doc:"Необязательное право манифеста, которое админ не дал: оно в denied_optional рукопожатия"`
		Why   AddonAskWords `json:"why,omitempty" doc:"Зачем право сейчас, для админа: простой текст на ru или en. Длиннее 500 знаков панель обрезает"`
	}
}

type addonGrantAskOutput struct {
	Body struct {
		Scope string `json:"scope"`
		State string `json:"state" enum:"pending,granted,never" doc:"pending — просьба записана и ждёт админа, granted — право уже есть, never — админ попросил не спрашивать, просьба не записана"`
	}
}

// AddonScopeOffer is a scope as the admin would give it.
type AddonScopeOffer struct {
	Title          AddonWords `json:"title"`
	Text           AddonWords `json:"text" doc:"Что право даёт аддону, как в окне согласия"`
	Why            AddonWords `json:"why" doc:"Зачем право аддону, из манифеста: слова автора"`
	Objects        string     `json:"objects,omitempty" doc:"Чьи объекты открывает право (селектор); нет — у области объектов нет"`
	Danger         string     `json:"danger" enum:"low,sens,crit"`
	RequiresReauth bool       `json:"requires_reauth" doc:"Право критичное: ответ «дать» идёт с паролем и кодом 2FA, если она включена"`
	// Widens and Pairs are what the scope makes of the rest of the grant.
	Widens   []AddonWidenedScope `json:"widens" doc:"Права, которые у аддона уже есть и которые это право расширит: аддон, который сам меняет теги, читает по тегам всех"`
	Pairs    []AddonOfferPair    `json:"pairs" doc:"Что аддон сможет читать и куда отправить: пары, которых без этого права нет"`
	DevUntil *time.Time          `json:"dev_until,omitempty" doc:"До этого времени проработает весь грант, а не только это право: с ним грант кончается вместе с режимом разработчика"`
}

// AddonWidenedScope is a scope the grant holds as it is once the admin gives the one asked for.
type AddonWidenedScope struct {
	Scope   string     `json:"scope"`
	Title   AddonWords `json:"title"`
	Text    AddonWords `json:"text" doc:"Что право даст аддону теперь"`
	Objects string     `json:"objects,omitempty" doc:"Чьи объекты право откроет теперь; нет — у области объектов нет"`
	Danger  string     `json:"danger" enum:"low,sens,crit"`
}

// AddonOfferPair is what the addon reads and every way it can leave the panel by (И6).
type AddonOfferPair struct {
	Reads AddonWords   `json:"reads"`
	To    []AddonWords `json:"to"`
}

// AddonGrantRequestView is a request of an addon for a scope as the admin answers it.
type AddonGrantRequestView struct {
	Scope       string           `json:"scope"`
	State       string           `json:"state" enum:"pending,granted,denied,never" doc:"pending — ждёт ответа, granted — право у аддона есть, denied — отказ, never — больше не спрашивать"`
	Why         AddonWords       `json:"why" doc:"Слова аддона в просьбе"`
	RequestedAt time.Time        `json:"requested_at"`
	AnsweredAt  *time.Time       `json:"answered_at,omitempty"`
	Offer       *AddonScopeOffer `json:"offer,omitempty" doc:"Что получит аддон, если дать право. Нет поля — право уже есть или панель не может о нём сказать (refused)"`
	Refused     string           `json:"refused,omitempty" doc:"Код, с которым ответ «дать» сейчас получит отказ: dev_mode_off — право режима разработчика, а он выключен; segment_required — праву нужен сегмент, его выдают изменением гранта; scope_exclusive — держатель один на панель, его меняют отдельно; grant_suspended — режим, в котором одобрен грант, закончился: нужно новое одобрение аддона; tier_denied — область не для этого уровня; manifest_invalid — манифест не проходит проверку этой версии панели"`
}

type addonGrantRequestsInput struct {
	IID string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
}

type addonGrantRequestsOutput struct {
	Body struct {
		Rev      int64                   `json:"rev" doc:"rev гранта, по которому решает админ: с ним идёт ответ «дать»"`
		Requests []AddonGrantRequestView `json:"requests" doc:"Последняя просьба на каждую область, новые сверху"`
	}
}

type addonGrantAnswerInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Scope    string `json:"scope" minLength:"1" maxLength:"64"`
		Answer   string `json:"answer" enum:"granted,denied,never" doc:"granted — дать право, как его просит манифест; denied — отказать, аддон может попросить снова через 7 дней после просьбы; never — не спрашивать больше"`
		Rev      int64  `json:"rev,omitempty" minimum:"0" doc:"granted: rev из списка просьб. Грант с тех пор изменился — 409 permissions_changed"`
		Password string `json:"password,omitempty" maxLength:"256" doc:"granted у критичного права (requires_reauth): пароль админа"`
		TOTP     string `json:"totp,omitempty" maxLength:"16" doc:"granted у критичного права: код из приложения, если включена 2FA"`
	}
}

type addonGrantAnswerOutput struct {
	Body struct {
		Scope string `json:"scope"`
		State string `json:"state" enum:"granted,denied,never"`
		Rev   int64  `json:"rev,omitempty" doc:"granted: новый rev гранта"`
	}
}

func (h *handlers) registerAddonGrantRequests() {
	huma.Register(h.api, huma.Operation{OperationID: "request-addon-grant", Method: http.MethodPost, Path: "/api/v1/addon/grant/requests",
		Summary: "Попросить у админа необязательное право",
		Description: "Только на слушателе аддонов. Просить можно право из `denied_optional`: другое — 403 `scope_denied`. Одна просьба на область раз в 7 дней, " +
			"считая от просьбы, — раньше 429 `rate_limited` со значением `grant_requests` и `Retry-After`, что бы админ ни ответил. " +
			"Выданное право приходит элементом `grant.changed`.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}, DefaultStatus: http.StatusAccepted}, h.requestAddonGrant)
	op := sessionOps(tagAddonsV3)
	huma.Register(h.api, op("list-addon-grant-requests", http.MethodGet, grantRequestsPath, "Просьбы аддона о правах", 0), h.listAddonGrantRequests)
	answer := op("answer-addon-grant-request", http.MethodPost, grantRequestsPath, "Ответить на просьбу аддона о праве", 0)
	answer.Description = "«Дать» выдаёт право ровно так, как его просит манифест и показывает список просьб: сузить его можно потом. " +
		"Критичное право берёт пароль и код 2FA, если она включена. Право режима разработчика выдаётся, пока режим включён у отвечающего админа, иначе 409 `dev_mode_off`; " +
		"почему ещё право нельзя дать этим ответом, говорит `refused` в списке. " +
		"Ответ можно менять, пока права у аддона нет; просьбы нет — 404."
	huma.Register(h.api, answer, h.answerAddonGrantRequest)
}

func (h *handlers) requestAddonGrant(ctx context.Context, in *addonGrantAskInput) (*addonGrantAskOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	why := spec.CleanWhy(manifest.Text{string(spec.LangRu): in.Body.Why.Ru, string(spec.LangEn): in.Body.Why.En})
	var state v3auth.RequestState
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		state, err = h.d.AddonGrants.RequestScope(ctx, q, p.IID, in.Body.Scope, why)
		return err
	})
	if err != nil {
		return nil, localized(askRefusal(err, in.Body.Scope), in.lang)
	}
	out := &addonGrantAskOutput{}
	out.Body.Scope, out.Body.State = in.Body.Scope, string(state)
	return out, nil
}

// askRefusal is what the addon is told of a request the store refused.
func askRefusal(err error, scope string) error {
	var soon *v3auth.AskedTooSoonError
	switch {
	case errors.As(err, &soon):
		return v3auth.RateLimited(grantRequestsLimit, soon.Wait)
	case errors.Is(err, v3auth.ErrNotOffered):
		return addonProblem(addonauth.CodeScopeDenied, &huma.ErrorDetail{Location: "scope", Message: string(addonauth.CodeScopeDenied), Value: scope})
	case errors.Is(err, v3auth.ErrNotFound): // removed since the token was read: the next request says so too
		return v3auth.NewProblem(addonauth.CodeUnauthorized, spec.LangEn)
	}
	return err
}

func (h *handlers) listAddonGrantRequests(ctx context.Context, in *addonGrantRequestsInput) (*addonGrantRequestsOutput, error) {
	asked, err := h.addonRequests(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	offers, refused := h.scopeOffers(ctx, asked)
	if _, code := giveRefusal(refused); refused != nil && code == "" {
		return nil, refused
	}
	out := &addonGrantRequestsOutput{}
	out.Body.Rev, out.Body.Requests = asked.Install.Grant.Rev, make([]AddonGrantRequestView, 0, len(asked.Requests))
	for _, r := range asked.Requests {
		view := AddonGrantRequestView{Scope: r.Scope, State: string(r.State), Why: addonWords(r.Why), RequestedAt: r.RequestedAt.UTC()}
		if !r.AnsweredAt.IsZero() {
			at := r.AnsweredAt.UTC()
			view.AnsweredAt = &at
		}
		if r.State != v3auth.RequestGranted {
			if view.Offer, view.Refused, err = viewOffer(offers, refused, r.Scope); err != nil {
				return nil, err
			}
		}
		out.Body.Requests = append(out.Body.Requests, view)
	}
	return out, nil
}

// viewOffer is what the admin would give of scope and the code the panel would refuse him with, ""
// for none: for the whole installation (refused, offers nil then), or for the scope.
func viewOffer(offers *v3auth.ScopeOffers, refused error, scope string) (*AddonScopeOffer, string, error) {
	var offer v3auth.ScopeOffer
	if refused == nil {
		offer, refused = offers.Of(scope)
	}
	if refused != nil {
		if _, code := giveRefusal(refused); code != "" {
			return nil, code, nil
		}
		return nil, "", refused
	}
	_, code := giveRefusal(offer.Refused)
	return offerView(scope, offer), code, nil
}

func offerView(scope string, offer v3auth.ScopeOffer) *AddonScopeOffer {
	view := &AddonScopeOffer{Title: scopeTitle(scope), Text: addonWords(offer.Text), Why: addonWords(offer.Why),
		Objects: string(offer.Objects), Danger: offer.Danger.String(), RequiresReauth: offer.Danger >= spec.DangerCrit,
		Widens: make([]AddonWidenedScope, 0, len(offer.Widened)), Pairs: make([]AddonOfferPair, 0, len(offer.Pairs))}
	for _, w := range offer.Widened {
		view.Widens = append(view.Widens, AddonWidenedScope{Scope: w.Scope, Title: scopeTitle(w.Scope), Text: addonWords(w.Text),
			Objects: string(w.Objects), Danger: w.Danger.String()})
	}
	for _, p := range offer.Pairs {
		pair := AddonOfferPair{Reads: addonWords(p.Reads), To: make([]AddonWords, 0, len(p.To))}
		for _, to := range p.To {
			pair.To = append(pair.To, addonWords(to))
		}
		view.Pairs = append(view.Pairs, pair)
	}
	if until := offer.Change.DevUntil; !until.IsZero() {
		until = until.UTC()
		view.DevUntil = &until
	}
	return view
}

func scopeTitle(scope string) AddonWords {
	title := spec.Scopes[scope].Title
	return AddonWords{Ru: title.Ru, En: title.En}
}

// addonRequests reads the requests of iid, 404 for an installation that is not there.
func (h *handlers) addonRequests(ctx context.Context, iid string) (v3store.GrantRequests, error) {
	asked, err := h.d.AddonGrants.Requests(ctx, h.d.Store.Q, iid)
	return asked, answerRefusal(err)
}

// scopeOffers are what the admin of the request may give the installation, in his developer mode
// while it is on. A grant whose own mode ended is none to add to.
func (h *handlers) scopeOffers(ctx context.Context, asked v3store.GrantRequests) (*v3auth.ScopeOffers, error) {
	if asked.Install.Grant.DevEnded(h.d.Now()) {
		return nil, &v3auth.SuspendedError{Reason: v3auth.SuspendDevMode}
	}
	until, err := h.d.AddonGrants.DevModeUntil(ctx, h.d.Store.Q, sessionOf(ctx).AdminID)
	if err != nil {
		return nil, err
	}
	return v3auth.OffersOf(asked.Install, asked.Manifest, until)
}

func (h *handlers) answerAddonGrantRequest(ctx context.Context, in *addonGrantAnswerInput) (*addonGrantAnswerOutput, error) {
	if err := requireOwner(ctx, "answer"); err != nil {
		return nil, err
	}
	out := &addonGrantAnswerOutput{}
	out.Body.Scope, out.Body.State = in.Body.Scope, in.Body.Answer
	var err error
	if answer := v3auth.RequestState(in.Body.Answer); answer == v3auth.RequestGranted {
		out.Body.Rev, err = h.giveRequestedScope(ctx, in)
	} else {
		err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
			return h.d.AddonGrants.RefuseRequest(ctx, q, in.IID, in.Body.Scope, answer, sessionOf(ctx).AdminID)
		})
	}
	if err != nil {
		return nil, answerRefusal(err)
	}
	return out, nil
}

// giveRequestedScope gives the installation the scope it asked for as the manifest asks it, and
// gives the new rev of its grant. A critical one takes the admin's password (Р10), asked for
// before the transaction, which hashing would hold open: what he confirms is bound to the grant
// he read by its rev, under the lock as well (v3auth.ErrStale).
func (h *handlers) giveRequestedScope(ctx context.Context, in *addonGrantAnswerInput) (int64, error) {
	if err := h.addonsV3Here(); err != nil {
		return 0, err
	}
	asked, err := h.addonRequests(ctx, in.IID)
	if err != nil {
		return 0, err
	}
	if !slices.ContainsFunc(asked.Requests, func(r v3auth.GrantRequest) bool { return r.Scope == in.Body.Scope }) {
		return 0, v3auth.ErrNotFound
	}
	if in.Body.Rev != asked.Install.Grant.Rev {
		return 0, v3auth.ErrStale
	}
	offers, err := h.scopeOffers(ctx, asked)
	if err != nil {
		return 0, err
	}
	offer, err := offers.Of(in.Body.Scope)
	if err == nil {
		err = offer.Refused
	}
	if err != nil {
		return 0, err
	}
	admin, err := h.d.Store.Q.GetAdmin(ctx, sessionOf(ctx).AdminID)
	if err != nil {
		return 0, err
	}
	if offer.Danger >= spec.DangerCrit {
		if err := h.reauth(ctx, admin, in.Body.Password, strings.TrimSpace(in.Body.TOTP)); err != nil {
			return 0, err
		}
	}
	change := offer.Change
	change.By = admin.ID
	var rev int64
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		rev, err = h.d.AddonGrants.GrantRequest(ctx, q, in.IID, in.Body.Scope, change)
		return err
	})
	return rev, err
}

// giveRefusal is the status and the code the admin's answer is refused with for err, 0 and "" for
// an error that is no refusal.
func giveRefusal(err error) (status int, code string) {
	var refused *spec.InstallError
	var suspended *v3auth.SuspendedError
	switch {
	case errors.Is(err, v3auth.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, v3auth.ErrStale):
		return http.StatusConflict, "permissions_changed"
	case errors.Is(err, v3auth.ErrNotOffered):
		return http.StatusConflict, "scope_not_offered"
	case errors.Is(err, v3auth.ErrDevModeOff):
		return http.StatusConflict, "dev_mode_off"
	case errors.Is(err, v3auth.ErrSegmentWanted):
		return http.StatusConflict, "segment_required"
	case errors.Is(err, v3auth.ErrExclusive):
		return http.StatusConflict, "scope_exclusive"
	case errors.As(err, &suspended):
		return http.StatusConflict, string(addonauth.CodeGrantSuspended)
	case errors.As(err, &refused):
		return spec.Errors[refused.Code].Status, refused.Code
	}
	return 0, ""
}

// answerRefusal is err as the admin's API answers it: a refusal of giveRefusal with its status, any
// other error as it is.
func answerRefusal(err error) error {
	status, code := giveRefusal(err)
	if status == 0 {
		return err
	}
	return huma.NewError(status, code)
}
