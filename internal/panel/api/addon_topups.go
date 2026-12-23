package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
)

// The top-ups of an account's balance by a transfer through an addon (spec §16.3, billing:invoice,
// addon_api.yaml): a draft with its amount, then the picture of the transfer, which the admin checks.
// The addon names the subscriber's message and the panel finds the picture in what it gave the addon
// itself: an id of a file from the addon could be another subscriber's transfer.

type addonTopupInput struct {
	AddonAccountInput
	Body struct {
		_      struct{}       `additionalProperties:"true"`
		Amount *BalanceAmount `json:"amount,omitempty" doc:"Сумма в валюте баланса; без неё черновик ждёт сумму"`
	}
}

// AddonAccountTopupInput is an operation of a top-up of the account.
type AddonAccountTopupInput struct {
	AddonAccountInput
	ID int64 `path:"id" minimum:"1" doc:"id пополнения этого аккаунта"`
}

type addonTopupAmountInput struct {
	AddonAccountTopupInput
	Body struct {
		_      struct{}      `additionalProperties:"true"`
		Amount BalanceAmount `json:"amount"`
	}
}

type addonTopupPictureInput struct {
	AddonAccountTopupInput
	Body struct {
		_         struct{} `additionalProperties:"true"`
		MessageID int64    `json:"message_id" minimum:"1" doc:"Входящее сообщение подписчика с картинкой перевода, не старше 48 часов"`
		// FileID is refused rather than passed over as any unknown field: the addon must see that the
		// picture it names is not the one the admin gets.
		FileID any `json:"file_id,omitempty" hidden:"true"`
	}
}

type addonTopupOutput struct{ Body account.AccountTopup }

func (h *handlers) registerAddonTopups() {
	create := accountAct("create-account-topup", http.MethodPost, "/api/v1/accounts/{account}/topups", "Начать пополнение баланса",
		"Черновик пополнения переводом: у аккаунта он один, новый заменяет прежний. Баланс выключен, сумма вне границ или заявок на проверке уже слишком много — 409 `account_refused`.")
	create.DefaultStatus = http.StatusCreated
	huma.Register(h.api, create, h.createAccountTopup)
	const foreign = " Чужое или удалённое пополнение — 404 `object_denied`, уже отправленное — 409 `account_refused` с причиной `topup_gone`."
	huma.Register(h.api, accountAct("update-account-topup", http.MethodPatch, "/api/v1/accounts/{account}/topups/{id}", "Сменить сумму пополнения",
		"Только у черновика."+foreign), h.updateAccountTopup)
	cancel := accountAct("cancel-account-topup", http.MethodDelete, "/api/v1/accounts/{account}/topups/{id}", "Отменить пополнение", "Только черновик."+foreign)
	cancel.DefaultStatus = http.StatusNoContent
	huma.Register(h.api, cancel, h.cancelAccountTopup)
	huma.Register(h.api, accountAct("submit-account-topup", http.MethodPost, "/api/v1/accounts/{account}/topups/{id}/submit", "Отправить пополнение на проверку",
		"Картинку перевода панель берёт из сообщения подписчика сама, `file_id` операция не принимает. Сообщения нет, оно старше 48 часов, не от подписчика или без картинки — 404 `object_denied`. "+
			"Картинка уже подана с другой заявкой — 409 `account_refused` с причиной `photo_used`; отклонённую может подать снова тот же аккаунт."+foreign), h.submitAccountTopup)
}

func (h *handlers) createAccountTopup(ctx context.Context, in *addonTopupInput) (*addonTopupOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	var amount *account.Money
	if a := in.Body.Amount; a != nil {
		if err := a.check(); err != nil {
			return nil, err
		}
		amount = &account.Money{Minor: a.Minor, Currency: a.Currency, Exp: a.Exp}
	}
	t, err := h.accounts().StartTopup(ctx, tgID, amount)
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	return &addonTopupOutput{Body: t}, nil
}

func (h *handlers) updateAccountTopup(ctx context.Context, in *addonTopupAmountInput) (*addonTopupOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	a := in.Body.Amount
	if err := a.check(); err != nil {
		return nil, err
	}
	t, err := h.accounts().SetTopupAmount(ctx, tgID, in.ID, account.Money{Minor: a.Minor, Currency: a.Currency, Exp: a.Exp})
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	return &addonTopupOutput{Body: t}, nil
}

func (h *handlers) cancelAccountTopup(ctx context.Context, in *AddonAccountTopupInput) (*struct{}, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	return nil, localized(account.Refused(h.accounts().CancelTopup(ctx, tgID, in.ID)), in.lang)
}

func (h *handlers) submitAccountTopup(ctx context.Context, in *addonTopupPictureInput) (*addonTopupOutput, error) {
	p, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	if in.Body.FileID != nil {
		return nil, fieldErr("body.file_id", "not taken: the panel finds the picture by message_id")
	}
	// The chat is the account's own, whatever message the addon names.
	message := v3store.BotMessage{Chat: tgID, ID: in.Body.MessageID}
	fileID, uniqueID, err := v3store.NewBotMessages(h.d.Store.Q).Picture(ctx, p.IID, message, h.d.Now())
	if errors.Is(err, v3auth.ErrNotFound) {
		return nil, localized(account.Refused(account.ErrNotFound), in.lang)
	}
	if err != nil {
		return nil, err
	}
	t, err := h.accounts().SubmitTopup(ctx, tgID, in.ID, billing.Picture{FileID: fileID, UniqueID: uniqueID})
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	h.audit(ctx, 0, "balance.topup_sent", "tg", strconv.FormatInt(tgID, 10), map[string]any{"topup": t.Topup, "amount": t.Amount.Minor, "currency": t.Amount.Currency})
	return &addonTopupOutput{Body: t}, nil
}
