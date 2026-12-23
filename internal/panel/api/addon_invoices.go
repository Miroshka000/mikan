package api

import (
	"context"
	"net/http"
	"reflect"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/bot/ask"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/billing"
)

// What an account buys or takes through an addon (spec §16.3, billing:invoice, addon_api.yaml): an
// invoice of any offer, the free trial and the free plan. The account is the interaction's. Its balance
// mikan's own addon spends by itself; for any other the panel asks the subscriber first (package ask).

type addonInvoiceInput struct {
	AddonAccountInput
	Body struct {
		_      struct{} `additionalProperties:"true"`
		Kind   string   `json:"kind" enum:"new,renew,package,device,trial" doc:"kind оффера"`
		Offer  string   `json:"offer" minLength:"1" maxLength:"64" doc:"id оффера"`
		User   int64    `json:"user,omitempty" minimum:"1" doc:"user оффера: у renew, package и device"`
		Method string   `json:"method" minLength:"1" maxLength:"64" doc:"Способ из prices оффера"`
	}
}

type addonInvoiceOutput struct {
	Status int
	Body   account.AccountInvoice
}

type addonGivenOutput struct{ Body account.AccountGiven }

func (h *handlers) registerAddonInvoices() {
	invoice := accountAct("create-account-invoice", http.MethodPost, "/api/v1/accounts/{account}/invoices", "Выставить счёт аккаунту",
		"Счёт по офферу аккаунта. Открытый счёт за ту же покупку возвращается ещё раз. С баланса списывает сразу только официальный аддон; "+
			"у остальных подписчика спрашивает панель, ответ — 202 `confirmation_pending`, вопрос ждёт час, итог — уведомление `payment.paid`. "+
			"Оффера нет или подписка чужая — 404 `object_denied`, отказ подписчику — 409 `account_refused`, касса не ответила — 503 `payment_unavailable`.")
	invoice.DefaultStatus = http.StatusCreated
	// One schema for both answers: a method of the SDKs' clients has one, and the projection goes by it.
	schema := h.api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[account.AccountInvoice](), true, "")
	invoice.Responses = map[string]*huma.Response{strconv.Itoa(http.StatusAccepted): {Description: "Панель спросила подписчика, счёта ещё нет",
		Content: map[string]*huma.MediaType{"application/json": {Schema: schema}}}}
	huma.Register(h.api, invoice, h.createAccountInvoice)
	huma.Register(h.api, accountAct("start-account-trial", http.MethodPost, "/api/v1/accounts/{account}/trial", "Выдать пробный период",
		"Новая подписка на пробный период, если он бесплатный и аккаунту ещё доступен. Отказ — 409 `account_refused`; `trial_paid` — пробный период платный, его покупают счётом."), h.startAccountTrial)
	huma.Register(h.api, accountAct("take-account-free-plan", http.MethodPost, "/api/v1/accounts/{account}/free-plan", "Выдать бесплатный тариф",
		"Новая подписка на бесплатный тариф, если он аккаунту сейчас доступен. Отказ — 409 `account_refused`."), h.takeAccountFreePlan)
}

func (h *handlers) createAccountInvoice(ctx context.Context, in *addonInvoiceInput) (*addonInvoiceOutput, error) {
	p, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	o, err := h.accounts().Order(ctx, tgID, account.Purchase{Kind: in.Body.Kind, Offer: in.Body.Offer, User: in.Body.User})
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	if in.Body.Method == billing.Balance && !spendsBalance(p) {
		return h.askForBalance(ctx, p, tgID, o, in)
	}
	invoice, err := h.accounts().Invoice(ctx, tgID, o, in.Body.Method)
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	h.audit(ctx, 0, "payment.invoice", "payment", strconv.FormatInt(invoice.Payment, 10), map[string]any{"kind": o.Kind, "offer": in.Body.Offer,
		"method": in.Body.Method, "amount": invoice.Amount.Minor, "currency": invoice.Amount.Currency, "status": invoice.Status})
	return &addonInvoiceOutput{Status: http.StatusCreated, Body: invoice}, nil
}

// spendsBalance: the balance of a subscriber pays at once for what p asks (§4.3). It goes by the tier of
// the installation alone.
func spendsBalance(p v3auth.Principal) bool {
	return p.Tier == addonauth.TierOfficial || p.Tier == addonauth.TierCore
}

// askForBalance has the panel ask the subscriber whether the balance may pay for o.
func (h *handlers) askForBalance(ctx context.Context, p v3auth.Principal, tgID int64, o billing.Order, in *addonInvoiceInput) (*addonInvoiceOutput, error) {
	asked, cost, err := h.d.AddonQuestions.Balance(ctx, p.IID, tgID, o)
	if err != nil {
		return nil, notAsked(err, ask.ScopeInvoice, in.lang)
	}
	h.audit(ctx, 0, "payment.asked", "tg", strconv.FormatInt(tgID, 10), map[string]any{"kind": o.Kind, "offer": in.Body.Offer, "amount": cost.Amount, "currency": cost.Currency})
	until := asked.ExpiresAt.UTC()
	return &addonInvoiceOutput{Status: http.StatusAccepted, Body: account.AccountInvoice{Status: string(addonauth.CodeConfirmationPending), Title: cost.Title,
		Amount: account.MoneyOf(cost.Amount, cost.Currency), ExpiresAt: &until}}, nil
}

func (h *handlers) startAccountTrial(ctx context.Context, in *AddonAccountInput) (*addonGivenOutput, error) {
	return h.give(ctx, in, "user.trial", h.accounts().Trial)
}

func (h *handlers) takeAccountFreePlan(ctx context.Context, in *AddonAccountInput) (*addonGivenOutput, error) {
	return h.give(ctx, in, "user.free_plan", h.accounts().FreePlan)
}

// give gives the account of the call a subscription for nothing, which the journal has as line.
func (h *handlers) give(ctx context.Context, in *AddonAccountInput, line string, what func(ctx context.Context, tgID int64) (account.AccountGiven, error)) (*addonGivenOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	given, err := what(ctx, tgID)
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	h.audit(ctx, 0, line, "user", strconv.FormatInt(given.User, 10), nil)
	return &addonGivenOutput{Body: given}, nil
}
