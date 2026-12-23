package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
)

// Money an addon gives an account by its scope balance:credit (spec §4.3, addon_api.yaml), within its
// budget credit_minor_per_day.

func init() { addonReckons("credit-account-balance") }

const (
	// balanceExp is how many digits after the point the currencies of the balance have: it is
	// kept in hundredths of any of them.
	balanceExp = 2
	// creditReasonMax bounds the reason in characters, as the note of adjust-balance.
	creditReasonMax = 200
)

type creditBalanceInput struct {
	AddonHintLang
	Account string `path:"account" doc:"Ручка аккаунта acc_… этой установки"`
	Body    struct {
		_      struct{}      `additionalProperties:"true"`
		Amount BalanceAmount `json:"amount"`
		Reason string        `json:"reason" minLength:"1" maxLength:"200" doc:"За что: видит только админ в журнале"`
	}
}

// BalanceAmount is money put on a balance: a credit, a top-up.
type BalanceAmount struct {
	_        struct{} `additionalProperties:"true"`
	Minor    int64    `json:"minor" minimum:"1" maximum:"1000000000" doc:"В наименьших единицах валюты"`
	Currency string   `json:"currency" minLength:"1" maxLength:"8" doc:"Валюта баланса"`
	Exp      int      `json:"exp" doc:"Сколько знаков после запятой у валюты: у валют баланса 2"`
}

// check refuses an amount written in other units than the balance is kept in.
func (a BalanceAmount) check() error {
	if a.Exp != balanceExp {
		return fieldErr("body.amount.exp", "expected "+strconv.Itoa(balanceExp))
	}
	return nil
}

func (h *handlers) registerAddonBalance() {
	op := accountOperation("credit-account-balance", "/api/v1/balances/{account}/credits", "Начислить на баланс",
		"Только на слушателе аддонов. Сумма тратит бюджет `credit_minor_per_day`. Нового остатка в ответе нет. Подписчик видит в истории баланса имя аддона, причину — только админ в журнале.")
	op.Method, op.DefaultStatus = http.MethodPost, http.StatusNoContent
	huma.Register(h.api, op, h.creditAccountBalance)
}

func (h *handlers) creditAccountBalance(ctx context.Context, in *creditBalanceInput) (*struct{}, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	tgID, err := v3store.NewHandles(h.d.Store.Q).Account(ctx, p.IID, in.Account)
	if errors.Is(err, v3auth.ErrNotFound) {
		return nil, localized(account.Refused(account.ErrNotFound), in.lang)
	}
	if err != nil {
		return nil, err
	}
	amount := in.Body.Amount
	if err := amount.check(); err != nil {
		return nil, err
	}
	reason := spec.CleanLine(in.Body.Reason, creditReasonMax)
	if reason == "" {
		return nil, fieldErr("body.reason", "expected a text that can be read")
	}
	name, err := h.addonName(ctx, p)
	if err != nil {
		return nil, err
	}
	err = h.d.Billing.CreditBalance(ctx, billing.Credit{TgID: tgID, Amount: amount.Minor, Currency: amount.Currency, From: name})
	if errors.Is(err, billing.ErrCreditCurrency) {
		return nil, fieldErr("body.amount.currency", "expected the currency of the balance")
	}
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	// Under note, as adjust-balance has it: the words may name a person, and an operator who may not
	// see the subscribers does not read a note (people_mask.go).
	h.audit(ctx, sessionOf(ctx).AdminID, "balance.credit", "tg", strconv.FormatInt(tgID, 10),
		map[string]any{"amount": amount.Minor, "currency": amount.Currency, "note": reason})
	return nil, nil
}

// addonName is what a subscriber reads as the name of p: that of its manifest in the bot's language,
// else in the other one. A manifest this panel no longer reads leaves its ref.
func (h *handlers) addonName(ctx context.Context, p v3auth.Principal) (string, error) {
	body, err := h.d.Store.Q.GetAddonGrantManifest(ctx, p.ManifestSHA256)
	if err != nil {
		return "", fmt.Errorf("the manifest of %s: %w", p.IID, err)
	}
	var name manifest.Text
	if m, err := manifest.Parse(body); err == nil {
		name = spec.TextsOf(m).Name
	}
	return cmp.Or(name[h.botLang(ctx)], name[string(spec.LangEn)], name[string(spec.LangRu)], p.Ref), nil
}

// botLang is the language the bot speaks to subscribers.
func (h *handlers) botLang(ctx context.Context) string {
	if h.d.Gateway != nil {
		return h.d.Gateway.Lang(ctx)
	}
	lang, _ := h.d.Settings.Lang(ctx)
	return lang
}
