package api

import (
	"context"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/subpage"
)

// The shop on the addon listener (spec §8.5, §16.9.3, addon_api.yaml): what the panel sells, what the
// account of the interaction may buy now and whether it may bring a promo code. The account is the
// interaction's, checked by the middleware against the one of the path.

type addonShopOutput struct {
	Body account.Shop
}

type addonOffersInput struct {
	AddonHintLang
	Account string `path:"account" doc:"Ручка аккаунта acc_… этой установки"`
	User    int64  `query:"user" minimum:"1" doc:"Только офферы этой подписки аккаунта"`
	Kind    string `query:"kind" enum:"package,device,trial,free" doc:"Что ещё можно купить или взять; без него — продление и новые подписки"`
}

type addonOffersOutput struct {
	Body struct {
		Items []account.Offer `json:"items"`
	}
}

type addonPromocodesInput struct {
	AddonHintLang
	Account string `path:"account" doc:"Ручка аккаунта acc_… этой установки"`
}

type addonPromocodesOutput struct {
	Body struct {
		Accepts bool `json:"accepts" doc:"Mini App принимает промокоды у этого подписчика"`
	}
}

func (h *handlers) registerAddonShop() {
	huma.Register(h.api, accountOperation("get-shop", "/api/v1/shop", "Магазин",
		"Настройки магазина: продаёт ли панель сейчас, какие способы оплаты работают, есть ли пробный период и бесплатный тариф. Тарифы, сроки и цены — в офферах аккаунта: цена продления зависит от подписки."), h.getAddonShop)
	huma.Register(h.api, accountOperation("list-account-offers", "/api/v1/accounts/{account}/offers", "Офферы аккаунта",
		"Что аккаунт может купить или взять сейчас. Цена у каждого способа оплаты своя и такая, какой её выставит счёт. С `user` — только то, что продаётся этой подписке; чужая подписка — 404."), h.listAccountOffers)
	huma.Register(h.api, accountOperation("list-account-promocodes", "/api/v1/accounts/{account}/promocodes", "Промокоды аккаунта",
		"Принимает ли Mini App промокоды у этого подписчика. Самих кодов в ответе нет."), h.listAccountPromocodes)
}

// accountsTag groups the operations of the accounts: a client of the SDKs has them under it, while
// those tagged addon are the runtime's own.
const accountsTag = "accounts"

// accountOperation is a read of the addon listener alone, with the installation's token mat_, which
// no scheme of the admin's API describes.
func accountOperation(id, path, summary, description string) huma.Operation {
	return accountAct(id, http.MethodGet, path, summary, description)
}

// accountAct is accountOperation of any method.
func accountAct(id, method, path, summary, description string) huma.Operation {
	op := kvOperation(id, method, path, summary, description)
	op.Tags = []string{accountsTag}
	return op
}

// accounts is the service of the accounts over the panel's stores.
func (h *handlers) accounts() *account.Service {
	d := h.d
	deps := account.Deps{Store: d.Store, Billing: d.Billing, Users: d.Users, Devices: d.Devices, Pages: subpage.NewService(d.Store.Q), Log: d.Log, Now: d.Now,
		Lang: func(ctx context.Context) string {
			if d.Gateway != nil {
				return d.Gateway.Lang(ctx)
			}
			lang, _ := d.Settings.Lang(ctx)
			return lang
		}}
	if d.Gateway != nil {
		deps.Channel = d.Gateway
	}
	if d.AddonGate != nil {
		deps.Rechecks = &d.AddonGate.rechecks
	}
	return account.New(deps)
}

// accountsFor are the accounts as p is answered: to an addon that is not mikan's own a payment from
// the balance is not offered, as it may not spend it by itself.
func (h *handlers) accountsFor(p v3auth.Principal) *account.Service {
	if p.Tier == addonauth.TierOfficial || p.Tier == addonauth.TierCore {
		return h.accounts()
	}
	return h.accounts().WithoutBalance()
}

// interlocutor is the installation that calls with the account of its interaction. The middleware
// lets nobody without both to an operation of an account; a call that got past it is refused.
func interlocutor(ctx context.Context, lang spec.Lang) (v3auth.Principal, int64, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok || p.Interaction == nil {
		return v3auth.Principal{}, 0, v3auth.NewProblem(addonauth.CodeInteractionRequired, lang)
	}
	return p, p.Interaction.TgID, nil
}

func (h *handlers) getAddonShop(ctx context.Context, _ *struct{}) (*addonShopOutput, error) {
	p, _ := v3auth.PrincipalOf(ctx)
	return &addonShopOutput{Body: h.accountsFor(p).Shop(ctx)}, nil
}

func (h *handlers) listAccountOffers(ctx context.Context, in *addonOffersInput) (*addonOffersOutput, error) {
	p, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	var kinds []string
	if in.Kind != "" {
		kinds = []string{in.Kind}
	}
	offers, err := h.accountsFor(p).Offers(ctx, tgID, in.User, kinds)
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	out := &addonOffersOutput{}
	out.Body.Items = offers
	return out, nil
}

func (h *handlers) listAccountPromocodes(ctx context.Context, in *addonPromocodesInput) (*addonPromocodesOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	out := &addonPromocodesOutput{}
	out.Body.Accepts, err = h.accounts().PromoCodes(ctx, tgID)
	return out, err
}
