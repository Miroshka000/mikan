package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// What the interlocutor asks an addon to do with his own account (spec §16.3, accounts:act,
// addon_api.yaml): the state of the bot's screen, the mark of a campaign, a new link and an unbound
// device within the admin's rules for subscribers. The account is the interaction's.

type addonMenuInput struct {
	AddonAccountInput
	Body struct {
		_         struct{} `additionalProperties:"true"`
		MessageID int64    `json:"message_id" minimum:"1" doc:"Сообщение, которое эта установка отправила в чат аккаунта"`
	}
}

type addonCurrentInput struct {
	AddonAccountInput
	Body struct {
		_    struct{} `additionalProperties:"true"`
		User int64    `json:"user" minimum:"1" doc:"id подписки этого аккаунта"`
	}
}

type addonCampaignInput struct {
	AddonAccountInput
	Body struct {
		_        struct{} `additionalProperties:"true"`
		Campaign string   `json:"campaign" pattern:"^c_" maxLength:"64" doc:"Параметр /start как есть: c_ и код кампании"`
	}
}

type addonCampaignOutput struct {
	Body struct {
		Tagged bool `json:"tagged" doc:"false — метка не записана: у аккаунта уже есть метка или подписка, или такой кампании нет"`
	}
}

// AddonAccountUserInput is an operation of a subscription of the account.
type AddonAccountUserInput struct {
	AddonAccountInput
	ID int64 `path:"id" minimum:"1" doc:"id подписки этого аккаунта"`
}

type addonAccountReissueOutput struct {
	Body struct {
		User     int64 `json:"user" doc:"id подписки"`
		Reissued bool  `json:"reissued"`
	}
}

type addonAccountDeviceInput struct {
	AddonAccountUserInput
	Device int64 `path:"device" minimum:"1" doc:"id устройства этой подписки"`
}

type addonAccountUnbindOutput struct {
	Body struct {
		User    int64 `json:"user" doc:"id подписки"`
		Device  int64 `json:"device" doc:"id устройства"`
		Unbound bool  `json:"unbound"`
	}
}

func (h *handlers) registerAddonAccountActs() {
	huma.Register(h.api, accountAct("set-account-menu", http.MethodPut, "/api/v1/accounts/{account}/menu", "Запомнить сообщение меню",
		"Состояние экрана бота: без `Idempotency-Key` и без строки в журнале. Сообщение отправила не эта установка — 404 `object_denied`."), h.setAccountMenu)
	huma.Register(h.api, accountAct("set-account-current", http.MethodPut, "/api/v1/accounts/{account}/current", "Сделать подписку текущей",
		"Состояние экрана бота: без `Idempotency-Key` и без строки в журнале. Подписка не этого аккаунта — 404 `object_denied`."), h.setAccountCurrent)
	huma.Register(h.api, accountAct("tag-account-campaign", http.MethodPost, "/api/v1/accounts/{account}/campaign", "Метка кампании аккаунта",
		"Аккаунт пришёл по ссылке кампании. Остаётся первая метка и только у аккаунта без подписок."), h.tagAccountCampaign)
	huma.Register(h.api, accountAct("reissue-account-user", http.MethodPost, "/api/v1/accounts/{account}/users/{id}/reissue", "Перевыпустить ссылку по просьбе подписчика",
		"В лимитах, которые админ задал подписчикам. Новую ссылку владельцу шлёт панель, в ответе её нет. Перевыпуск выключен или предел исчерпан — 409 `account_refused`."), h.reissueAccountUser)
	huma.Register(h.api, accountAct("unbind-account-device", http.MethodPost, "/api/v1/accounts/{account}/users/{id}/devices/{device}/unbind", "Отвязать устройство по просьбе подписчика",
		"В лимитах, которые админ задал подписчикам. Отвязка выключена или предел исчерпан — 409 `account_refused`."), h.unbindAccountDevice)
}

func (h *handlers) setAccountMenu(ctx context.Context, in *addonMenuInput) (*struct{}, error) {
	p, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	// The menu counts as the installation's own message from then on: another's must not become it.
	message := v3store.BotMessage{Chat: tgID, ID: in.Body.MessageID}
	known, err := v3store.NewBotMessages(h.d.Store.Q).Known(ctx, p.IID, []v3store.BotMessage{message}, h.d.Now())
	if err != nil {
		return nil, err
	}
	if known[message].Source != rules.Own {
		return nil, localized(account.Refused(account.ErrNotFound), in.lang)
	}
	return nil, h.accounts().SetMenu(ctx, tgID, message.ID)
}

func (h *handlers) setAccountCurrent(ctx context.Context, in *addonCurrentInput) (*struct{}, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	if err := h.accounts().SetCurrent(ctx, tgID, in.Body.User); err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	return nil, nil
}

func (h *handlers) tagAccountCampaign(ctx context.Context, in *addonCampaignInput) (*addonCampaignOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	out := &addonCampaignOutput{}
	out.Body.Tagged, err = h.accounts().TagCampaign(ctx, tgID, in.Body.Campaign)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (h *handlers) reissueAccountUser(ctx context.Context, in *AddonAccountUserInput) (*addonAccountReissueOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	if err := h.accounts().Reissue(ctx, tgID, in.ID); err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	if h.d.Telegram != nil {
		// The link is new already: its owner gets it though the addon hung up.
		h.d.Telegram.QueueReissued(context.WithoutCancel(ctx), in.ID)
	}
	out := &addonAccountReissueOutput{}
	out.Body.User, out.Body.Reissued = in.ID, true
	return out, nil
}

func (h *handlers) unbindAccountDevice(ctx context.Context, in *addonAccountDeviceInput) (*addonAccountUnbindOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	if err := h.accounts().Unbind(ctx, tgID, in.ID, in.Device); err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	h.audit(ctx, 0, "user.unbind_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"device": in.Device})
	out := &addonAccountUnbindOutput{}
	out.Body.User, out.Body.Device, out.Body.Unbound = in.ID, in.Device, true
	return out, nil
}
