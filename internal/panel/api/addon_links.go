package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/bot/ask"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/model"
	"mikan/internal/panel/tgate"
)

// The transfer and the unlink of a subscription an addon asks for (spec §8.5): the panel asks the
// owner with buttons of its own (package ask), and nothing moves without their yes.

type addonTransferInput struct {
	AddonHintLang
	ID   int64 `path:"id" minimum:"1" doc:"id подписки"`
	Body struct {
		_  struct{} `additionalProperties:"true"`
		To string   `json:"to" minLength:"1" maxLength:"64" doc:"Ручка аккаунта из взаимодействия: другому аккаунту подписку не передать"`
	}
}

type addonUnlinkInput struct {
	AddonHintLang
	ID int64 `path:"id" minimum:"1" doc:"id подписки"`
}

// AddonConfirmation is what waits for a subscriber's answer.
type AddonConfirmation struct {
	Status    string    `json:"status" enum:"confirmation_pending"`
	User      int64     `json:"user" doc:"id подписки"`
	ExpiresAt time.Time `json:"expires_at" doc:"До какого времени ждёт ответа"`
}

type addonConfirmationOutput struct{ Body AddonConfirmation }

func (h *handlers) registerAddonLinks() {
	tags, security := []string{"addon"}, []map[string][]string{{}}
	const refusals = " Бюджет `transfers_per_day` тратит и отказ. Бот выключен — 409 `bot_off`."
	huma.Register(h.api, huma.Operation{OperationID: "transfer-user", Method: http.MethodPost, Path: "/api/v1/users/{id}/transfer",
		Summary: "Попросить перенос подписки на аккаунт собеседника",
		Description: "Только на слушателе аддонов. Владельца спрашивает панель, без его «Да» подписка остаётся на месте; вопрос ждёт час. " +
			"Подписки нет, она без владельца, уже у собеседника или бот не может написать владельцу — один и тот же 404 `object_denied`. " +
			"Владельца уже спрашивают о другом аккаунте, он отказал этому меньше суток назад или у аккаунта предел подписок — 409 `account_refused`." + refusals,
		Tags: tags, Security: security, DefaultStatus: http.StatusAccepted}, h.transferUser)
	huma.Register(h.api, huma.Operation{OperationID: "unlink-user", Method: http.MethodPost, Path: "/api/v1/users/{id}/unlink",
		Summary: "Попросить отвязку подписки от аккаунта собеседника",
		Description: "Только на слушателе аддонов. Собеседника спрашивает панель, без его «Да» подписка остаётся на месте; вопрос ждёт час. " +
			"Чужая подписка — 404 `object_denied`." + refusals,
		Tags: tags, Security: security, DefaultStatus: http.StatusAccepted}, h.unlinkUser)
}

func (h *handlers) transferUser(ctx context.Context, in *addonTransferInput) (*addonConfirmationOutput, error) {
	p, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	if in.Body.To != p.Interaction.Account {
		return nil, questionRefusal(ctx, model.ErrNotFound, in.lang)
	}
	asked, err := h.d.AddonQuestions.Transfer(ctx, p.IID, in.ID, tgID)
	if err != nil {
		return nil, questionRefusal(ctx, err, in.lang)
	}
	h.audit(ctx, 0, "user.transfer_asked", "user", strconv.FormatInt(in.ID, 10), nil)
	return confirmationOf(asked), nil
}

func (h *handlers) unlinkUser(ctx context.Context, in *addonUnlinkInput) (*addonConfirmationOutput, error) {
	p, tgID, err := interlocutor(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	asked, err := h.d.AddonQuestions.Unlink(ctx, p.IID, in.ID, tgID)
	if err != nil {
		return nil, questionRefusal(ctx, err, in.lang)
	}
	h.audit(ctx, 0, "user.unlink_asked", "user", strconv.FormatInt(in.ID, 10), nil)
	return confirmationOf(asked), nil
}

func confirmationOf(asked v3store.Question) *addonConfirmationOutput {
	return &addonConfirmationOutput{Body: AddonConfirmation{Status: string(addonauth.CodeConfirmationPending), User: asked.User, ExpiresAt: asked.ExpiresAt.UTC()}}
}

// questionRefusal is err of a transfer or an unlink as an addon's call is answered. A refusal that
// tells of the subscription keeps what the call spent: given back, it would let the addon try id after
// id.
func questionRefusal(ctx context.Context, err error, lang spec.Lang) error {
	if !errors.Is(err, tgate.ErrOff) && !errors.Is(err, ask.ErrMayNot) && !errors.Is(err, model.ErrLinkLimit) {
		markOutsideWork(ctx)
	}
	return notAsked(err, ask.ScopeLink, lang)
}

// notAsked is err of a question (package ask), asked for by scope, as an addon's call is answered.
func notAsked(err error, scope string, lang spec.Lang) error {
	switch {
	case errors.Is(err, tgate.ErrOff):
		return huma.Error409Conflict("bot_off")
	case errors.Is(err, ask.ErrMayNot):
		return decisionProblem(addonauth.Decision{Code: addonauth.CodeScopeDenied, Status: http.StatusForbidden, Value: scope}, lang)
	}
	return localized(account.Refused(err), lang)
}
