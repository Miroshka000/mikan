package api

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
)

// The interlocutor's account on the addon listener (spec §4.7, §16.3, addon_api.yaml): the screen of
// a bot in one call, the balance, the channel, and what a subscription lets its subscriber do. The
// account is the interaction's; the states of a subscription are of any the grant of users:read
// covers.

type addonAccountInput struct {
	AddonHintLang
	Account string `path:"account" doc:"Ручка аккаунта acc_… этой установки"`
	// Expand is a string and not a list: the clients of the SDKs write no list into an address.
	Expand string `query:"expand" maxLength:"200" doc:"Разделы через запятую: subscriptions, offers, balance, membership, devices, pools; devices и pools лежат внутри подписок и приносят их с собой"`
}

type addonAccountOutput struct{ Body account.Account }

// AddonAccountInput is an operation of the account of the path.
type AddonAccountInput struct {
	AddonHintLang
	Account string `path:"account" doc:"Ручка аккаунта acc_… этой установки"`
}

type addonMembershipInput struct {
	AddonAccountInput
	Fresh bool `query:"fresh" doc:"Спросить Telegram мимо кэша, для кнопки «Я подписался»; не чаще раза в 3 секунды на аккаунт, чаще — ответ прошлой проверки"`
}

type addonMembershipOutput struct{ Body account.Membership }

type addonBalanceOutput struct{ Body account.AccountBalance }

type addonBalanceHistoryInput struct {
	AddonAccountInput
	Cursor string `query:"cursor" doc:"next_cursor прошлой страницы"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"100" default:"20"`
}

type addonBalanceHistoryOutput struct {
	Body struct {
		Items      []account.BalanceEntry `json:"items"`
		NextCursor *string                `json:"next_cursor" doc:"cursor следующей страницы; null — эта последняя"`
	}
}

type addonTopupDraftOutput struct {
	Body struct {
		Draft *account.AccountTopup `json:"draft" required:"false" doc:"Незаконченное пополнение переводом; null — его нет"`
	}
}

type addonUserStateInput struct {
	AddonHintLang
	ID int64 `path:"id" minimum:"1" doc:"id подписки"`
}

type addonGrantsLeftOutput struct{ Body account.GrantsLeft }

type addonUnbindStateOutput struct{ Body account.UnbindState }

type addonReissueStateOutput struct{ Body account.ReissueState }

func (h *handlers) registerAddonAccount() {
	huma.Register(h.api, accountOperation("get-account", "/api/v1/accounts/{account}", "Аккаунт собеседника",
		"Экран бота одним запросом: `expand` называет разделы. Имя подписки приходит с правом `users:read` и полями `pii`, метки устройств — с правом `devices:read` и полями `pii`; "+
			"ссылок, HWID и адресов в ответе нет."), h.getAddonAccount)
	huma.Register(h.api, accountOperation("get-account-membership", "/api/v1/accounts/{account}/membership", "Подписка аккаунта на канал",
		"Состоит ли аккаунт в канале сервиса. Telegram отвечает не дольше 3 секунд, иначе `member` — `null`."), h.getAccountMembership)
	huma.Register(h.api, accountOperation("get-account-balance", "/api/v1/accounts/{account}/balance", "Баланс аккаунта",
		"Баланс и границы одного пополнения. Админ не включил баланс — `{\"enabled\": false}` без других полей."), h.getAccountBalance)
	huma.Register(h.api, accountOperation("list-account-balance-history", "/api/v1/accounts/{account}/balance/history", "История баланса аккаунта",
		"Новое сверху. Следующую страницу даёт `cursor` из `next_cursor`. Баланс выключен — список пуст."), h.listAccountBalanceHistory)
	huma.Register(h.api, accountOperation("get-account-topup-draft", "/api/v1/accounts/{account}/topups/draft", "Незаконченное пополнение аккаунта",
		"Пополнение, которое ждёт суммы или снимка перевода, с реквизитами админа."), h.getAccountTopupDraft)
	huma.Register(h.api, accountOperation("get-user-grants-left", "/api/v1/users/{id}/grants-left", "Остаток пакетов трафика подписки",
		"Байты: основной трафик и группы серверов со своим лимитом."), h.getUserGrantsLeft)
	huma.Register(h.api, accountOperation("get-user-unbind-state", "/api/v1/users/{id}/unbind-state", "Может ли подписчик отвязать устройство",
		"Правила админа и сколько от них осталось."), h.getUserUnbindState)
	huma.Register(h.api, accountOperation("get-user-reissue-state", "/api/v1/users/{id}/reissue-state", "Может ли подписчик перевыпустить ссылку",
		"Правила админа и сколько от них осталось."), h.getUserReissueState)
}

func (h *handlers) getAddonAccount(ctx context.Context, in *addonAccountInput) (*addonAccountOutput, error) {
	p, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	sections, err := accountSections(in.Expand)
	if err != nil {
		return nil, err
	}
	a, err := h.accountsFor(p).Account(ctx, tgID, sections)
	if err != nil {
		return nil, err
	}
	a.Account = p.Interaction.Account
	return &addonAccountOutput{Body: a}, nil
}

// accountSections are the sections expand names, 422 for a word that is none.
func accountSections(expand string) ([]string, error) {
	if expand == "" {
		return nil, nil
	}
	sections := strings.Split(expand, ",")
	for i, section := range sections {
		sections[i] = strings.TrimSpace(section)
		if !slices.Contains(account.Sections, sections[i]) {
			return nil, huma.Error422UnprocessableEntity("validation failed", &huma.ErrorDetail{Location: "query.expand",
				Message: "expected some of " + strings.Join(account.Sections, ", "), Value: section})
		}
	}
	return sections, nil
}

func (h *handlers) getAccountMembership(ctx context.Context, in *addonMembershipInput) (*addonMembershipOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	return &addonMembershipOutput{Body: h.accounts().Member(ctx, tgID, in.Fresh)}, nil
}

func (h *handlers) getAccountBalance(ctx context.Context, in *AddonAccountInput) (*addonBalanceOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	b, err := h.accounts().Balance(ctx, tgID)
	if err != nil {
		return nil, err
	}
	return &addonBalanceOutput{Body: b}, nil
}

func (h *handlers) listAccountBalanceHistory(ctx context.Context, in *addonBalanceHistoryInput) (*addonBalanceHistoryOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	before := int64(0)
	if in.Cursor != "" {
		if before, err = strconv.ParseInt(in.Cursor, 10, 64); err != nil || before <= 0 {
			return nil, huma.Error422UnprocessableEntity("validation failed", &huma.ErrorDetail{Location: "query.cursor", Message: "expected next_cursor of the page before", Value: in.Cursor})
		}
	}
	items, next, err := h.accounts().History(ctx, tgID, before, in.Limit)
	if err != nil {
		return nil, err
	}
	out := &addonBalanceHistoryOutput{}
	out.Body.Items = items
	if next != 0 {
		cursor := strconv.FormatInt(next, 10)
		out.Body.NextCursor = &cursor
	}
	return out, nil
}

func (h *handlers) getAccountTopupDraft(ctx context.Context, in *AddonAccountInput) (*addonTopupDraftOutput, error) {
	_, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	out := &addonTopupDraftOutput{}
	out.Body.Draft, err = h.accounts().Draft(ctx, tgID)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (h *handlers) getUserGrantsLeft(ctx context.Context, in *addonUserStateInput) (*addonGrantsLeftOutput, error) {
	left, err := h.accounts().GrantsLeft(ctx, in.ID)
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	return &addonGrantsLeftOutput{Body: left}, nil
}

func (h *handlers) getUserUnbindState(ctx context.Context, in *addonUserStateInput) (*addonUnbindStateOutput, error) {
	st, err := h.accounts().UnbindState(ctx, in.ID)
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	return &addonUnbindStateOutput{Body: st}, nil
}

func (h *handlers) getUserReissueState(ctx context.Context, in *addonUserStateInput) (*addonReissueStateOutput, error) {
	st, err := h.accounts().ReissueState(ctx, in.ID)
	if err != nil {
		return nil, localized(account.Refused(err), in.lang)
	}
	return &addonReissueStateOutput{Body: st}, nil
}
