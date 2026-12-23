package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3pay"
)

// The payment adapters of protocol v3 as payment methods (spec §8.14): how each does, and the switch that
// offers it to the buyers. Their keys are the settings and secrets of the installation, saved with its
// form (addon_settings_admin.go). Only the admin's own session switches one: it decides where the money
// goes.

// Why a buyer is not offered a payment method (PaymentMethodView.Reason).
const (
	methodOff        = "off"
	methodIncomplete = "incomplete"
	methodReenter    = "secrets_reenter"
	methodNotPolling = "not_polling"
	methodSuspended  = "suspended"
	methodStopped    = "stopped"
	methodNoRubles   = "no_rubles"
)

// PaymentMethodFailure is the last failure of the adapter of a payment method.
type PaymentMethodFailure struct {
	Code string    `json:"code" doc:"Код адаптера или панели: addon_unavailable, addon_timeout, adapter_bad_answer, checkout_host_denied"`
	Host string    `json:"host,omitempty" doc:"При checkout_host_denied: хост страницы оплаты, которого нет в checkout_hosts"`
	At   time.Time `json:"at"`
}

// PaymentMethodView is a payment method.
type PaymentMethodView struct {
	IID           string                `json:"iid"`
	Name          AddonWords            `json:"name"`
	Help          AddonWords            `json:"help" doc:"Где взять ключи и куда вписать адрес уведомлений"`
	Version       string                `json:"version"`
	State         string                `json:"state" enum:"pending_consent,installing,running,suspended,stopped,crashloop,revoked,outdated,removed"`
	Enabled       bool                  `json:"enabled"`
	Available     bool                  `json:"available" doc:"Покупатель видит способ прямо сейчас"`
	Reason        string                `json:"reason,omitempty" enum:"off,incomplete,secrets_reenter,not_polling,suspended,stopped,no_rubles" doc:"Почему покупатель не видит способ: suspended — права приостановлены, stopped — аддон остановлен, secrets_reenter — панель не может расшифровать секрет, введите его заново, incomplete — не всё заполнено (missing), no_rubles — не принимает рубли, off — выключен, not_polling — включён, но не отвечает. Причин несколько — названа первая в этом порядке"`
	Missing       []string              `json:"missing" doc:"Имена незаполненных обязательных полей и секретов: пока они есть, способ не включить"`
	WebhookURL    string                `json:"webhook_url" doc:"Адрес для уведомлений в кабинете провайдера. Пусто — у панели нет адреса подписок, или смотрит оператор поддержки: в адресе секретный путь"`
	Currencies    []string              `json:"currencies"`
	Capabilities  []string              `json:"capabilities"`
	CheckoutHosts []string              `json:"checkout_hosts" doc:"Хосты страниц оплаты: на другой адаптер покупателя не отправит"`
	LastError     *PaymentMethodFailure `json:"last_error,omitempty" doc:"Последний сбой с запуска панели"`
}

type paymentMethodsOutput struct {
	Body struct {
		Items []PaymentMethodView `json:"items"`
	}
}

type paymentMethodOutput struct{ Body PaymentMethodView }

type paymentMethodInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

func (h *handlers) registerPaymentMethods() {
	op := sessionOps("payments")
	list := op("list-payment-methods", http.MethodGet, "/api/v1/payment-methods", "Способы оплаты: аддоны v3", 0)
	list.Description = "Платёжные адаптеры протокола v3. Их ключи и настройки — в `GET` и `PUT /api/v1/addon-installs/{iid}/settings`."
	huma.Register(h.api, list, h.listPaymentMethods)
	update := op("update-payment-method", http.MethodPatch, "/api/v1/payment-methods/{iid}", "Включить или выключить способ оплаты", 0)
	update.Description = "Включается заполненный способ, ключи которого принял провайдер: панель спрашивает его, до 40 секунд. Не хватает полей — 422 `setting_required` у `body.values.<поле>` и `body.secrets.<имя>`, " +
		"провайдер отказал — 422 `addon_problem` там же, способ не принимает рубли — 422 `payment_no_rubles`, адаптер не ответил — 503 `addon_unavailable`, настройки за это время сохранили — 409 `settings_changed`. " +
		"Выключенный способ не выставляет новых счетов, открытые дооплачиваются."
	huma.Register(h.api, update, h.updatePaymentMethod)
}

func (h *handlers) listPaymentMethods(ctx context.Context, _ *struct{}) (*paymentMethodsOutput, error) {
	out := &paymentMethodsOutput{}
	out.Body.Items = []PaymentMethodView{}
	if h.d.AddonPayments == nil {
		return out, nil
	}
	methods, err := h.d.AddonPayments.Methods(ctx)
	if err != nil {
		return nil, err
	}
	webhook := h.paymentWebhooks(ctx)
	for _, m := range methods {
		out.Body.Items = append(out.Body.Items, paymentMethodView(m, webhook))
	}
	return out, nil
}

func (h *handlers) updatePaymentMethod(ctx context.Context, in *paymentMethodInput) (*paymentMethodOutput, error) {
	if err := requireOwner(ctx, "enabled"); err != nil {
		return nil, err
	}
	// One is turned off without the addons of protocol 3 too: on again, they would bring it back on sale.
	if in.Body.Enabled {
		if err := h.addonsV3Here(); err != nil {
			return nil, err
		}
	}
	if h.d.AddonPayments == nil {
		return nil, answerRefusal(v3auth.ErrNotFound)
	}
	if err := h.d.AddonPayments.Switch(ctx, in.IID, in.Body.Enabled, sessionOf(ctx).AdminID); err != nil {
		return nil, methodRefusal(err)
	}
	m, ok, err := h.d.AddonPayments.Method(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, answerRefusal(v3auth.ErrNotFound)
	}
	return &paymentMethodOutput{Body: paymentMethodView(m, h.paymentWebhooks(ctx))}, nil
}

// methodRefusal is why a method is not switched, by the places of the form its admin fills in.
func methodRefusal(err error) error {
	switch {
	case errors.Is(err, v3pay.ErrNoMethod):
		return answerRefusal(v3auth.ErrNotFound)
	case errors.Is(err, v3pay.ErrCurrency):
		return fieldErr("body.enabled", "payment_no_rubles")
	}
	return settingsRefusal(err)
}

// paymentWebhooks gives the address of the notifications of a method. It has the secret path of the
// subscriptions and the token of the webhooks, which are not an operator's to see.
func (h *handlers) paymentWebhooks(ctx context.Context) func(iid string) string {
	if hidesSecrets(ctx) {
		return func(string) string { return "" }
	}
	sub := ""
	if h.d.SubBase != nil {
		sub = h.d.SubBase(ctx)
	}
	return h.d.Billing.AddonWebhookURLs(ctx, sub)
}

func paymentMethodView(m v3pay.Method, webhook func(iid string) string) PaymentMethodView {
	view := PaymentMethodView{IID: m.IID, Name: addonWords(m.Name), Help: addonWords(m.Help), Version: m.Version, State: string(m.State),
		Enabled: m.Enabled, Available: m.Ready(v3pay.Currency), Reason: methodReason(m), Missing: listOrEmpty(m.Missing), WebhookURL: webhook(m.IID),
		Currencies: listOrEmpty(m.Currencies), Capabilities: listOrEmpty(m.Capabilities), CheckoutHosts: listOrEmpty(m.CheckoutHosts)}
	if last := m.LastError; last != nil {
		view.LastError = &PaymentMethodFailure{Code: last.Code, Host: last.Host, At: last.At.UTC()}
	}
	return view
}

// methodReason is why a buyer is not offered m, "" for one he is: what only the admin mends first, and the
// adapter's silence last, as it may pass by itself.
func methodReason(m v3pay.Method) string {
	switch {
	case m.Ready(v3pay.Currency):
		return ""
	case m.Suspended:
		return methodSuspended
	case m.Stopped:
		return methodStopped
	case len(m.Reenter) > 0:
		return methodReenter
	case len(m.Missing) > 0:
		return methodIncomplete
	case !slices.Contains(m.Currencies, v3pay.Currency):
		return methodNoRubles
	case !m.Enabled:
		return methodOff
	}
	return methodNotPolling
}
