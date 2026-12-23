package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// The inbox of an addon on the addon listener (spec §12.3, inbox.yaml): the long poll that takes its
// items, the answer to one, the extension of a lease and the ack of events. The lanes, the leases
// and the waits are the dispatcher's (addons/inbox); here are the forms of addon_api.yaml within
// their bounds. An SDK of a later minor may send more, fields and lanes: the panel passes over what
// it does not know (§14.2).

const addonInboxPath = "/api/v1/addon/inbox"

type addonPollInput struct {
	AddonHintLang
	// The bounds are inbox.yaml's poll (TestAddonInboxKeepsToTheContract).
	Body struct {
		_      struct{} `additionalProperties:"true"`
		Lanes  []string `json:"lanes" maxItems:"64" maxLength:"64" doc:"Полосы, из которых взять элементы. Незнакомую полосу и не выданную установке опрос пропускает"`
		Max    int      `json:"max" minimum:"1" maximum:"100" doc:"Сколько элементов взять, не больше"`
		WaitMS int      `json:"wait_ms" minimum:"0" maximum:"25000" doc:"Сколько ждать первого элемента, мс"`
	}
}

// AddonInboxItem is an item of the inbox as a poll gives it (inbox.yaml, item).
type AddonInboxItem struct {
	ID         inbox.ItemID    `json:"id" doc:"Не меняется при повторной доставке. В полосе events — число из ленты, его берёт ack, в остальных — строка"`
	Lease      string          `json:"lease" doc:"Аренда этой доставки: ею отвечают на элемент и её продлевают"`
	Lane       string          `json:"lane"`
	Kind       string          `json:"kind" doc:"Вид элемента; незнакомый SDK пропускает"`
	DeadlineMS int64           `json:"deadline_ms" doc:"Сколько мс осталось на ответ, в полосе events — до конца аренды пачки"`
	Ctx        json.RawMessage `json:"ctx,omitempty" doc:"Что об элементе говорит панель: чья страница, кто её открыл"`
	Body       json.RawMessage `json:"body" doc:"Тело вида"`
}

type addonPollOutput struct {
	Body struct {
		Items []AddonInboxItem `json:"items"`
	}
}

// AddonInboxAnswer is the answer of an addon to an item, under a name of its own in the document of
// the API.
type AddonInboxAnswer inbox.Answer

type addonAnswerInput struct {
	AddonHintLang
	Lease string `path:"lease" doc:"Аренда элемента"`
	Body  AddonInboxAnswer
}

type addonExtendInput struct {
	AddonHintLang
	Lease string `path:"lease" doc:"Аренда элемента"`
	Body  struct {
		_  struct{} `additionalProperties:"true"`
		MS int64    `json:"ms" minimum:"1" doc:"На сколько мс от этого момента; больше предела полосы — до предела"`
	}
}

type addonExtendOutput struct {
	Body struct {
		DeadlineMS int64 `json:"deadline_ms" doc:"Сколько мс теперь осталось на ответ"`
	}
}

type addonAckInput struct {
	AddonHintLang
	Body struct {
		_    struct{} `additionalProperties:"true"`
		Lane string   `json:"lane" enum:"events"`
		UpTo int64    `json:"upto" minimum:"0" doc:"id последнего обработанного элемента: он и всё до него обработано"`
	}
}

type addonAckOutput struct {
	Body struct {
		UpTo int64 `json:"upto" doc:"Где курсор полосы теперь"`
	}
}

func (h *handlers) registerAddonInbox() {
	op := func(id, path, summary, description string, status int) huma.Operation {
		return huma.Operation{OperationID: id, Method: http.MethodPost, Path: addonInboxPath + path, Summary: summary,
			Description: "Только на слушателе аддонов. " + description, Tags: []string{"addon"}, Security: []map[string][]string{{}}, DefaultStatus: status}
	}
	short := func(id, path, summary, description string) huma.Operation {
		o := op(id, path, summary, description+" Тело — до 16 КиБ, больше — 413 `body_too_large`.", http.StatusOK)
		o.MaxBodyBytes = addonShortBodyMax
		return o
	}
	huma.Register(h.api, short("poll-addon-inbox", "/poll", "Взять элементы из очереди",
		"Длинный опрос: ответ приходит с первым элементом, а без элементов — через `wait_ms` пустым списком. Ожидающих опросов у установки не больше 8, "+
			"девятый получает 429 `rate_limited` со значением `pending_polls`. Приостановка, остановка и удаление установки заканчивают её опросы отказом."), h.pollAddonInbox)
	huma.Register(h.api, op("answer-addon-inbox", "/{lease}", "Ответить на элемент",
		"Аренда неизвестная, чужая или истёкшая — 404 `lease_unknown`: ответ не дошёл. Проблемы, код или сообщение сверх пределов справочника очереди — "+
			"422 `problems_invalid` с указателем на поле: аренда жива до дедлайна, исправленный ответ можно отправить снова.",
		http.StatusNoContent), h.answerAddonInbox)
	huma.Register(h.api, short("extend-addon-inbox", "/{lease}/extend", "Продлить аренду элемента",
		"Продлеваются аренды полосы `events` и элемента `lifecycle.migrate`, остальные — 409 `lease_not_extendable`. Аренды нет — 404 `lease_unknown`."), h.extendAddonInbox)
	huma.Register(h.api, short("ack-addon-inbox", "/ack", "Подтвердить события",
		"Курсор полосы `events` идёт только вперёд и не дальше последнего выданного `id`."), h.ackAddonInbox)
}

func (h *handlers) pollAddonInbox(ctx context.Context, in *addonPollInput) (*addonPollOutput, error) {
	g, err := addonGrantee(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	caller := addonCallerOf(ctx)
	items, err := h.d.AddonGate.Inbox.Poll(ctx, inbox.PollRequest{Grantee: g, ReadAt: caller.readAt, Credential: caller.credential,
		Lanes: in.Body.Lanes, Max: in.Body.Max, Wait: time.Duration(in.Body.WaitMS) * time.Millisecond})
	if err != nil {
		return nil, localized(err, in.lang)
	}
	out := &addonPollOutput{}
	out.Body.Items = make([]AddonInboxItem, len(items))
	for i, item := range items {
		out.Body.Items[i] = AddonInboxItem(item)
	}
	return out, nil
}

func (h *handlers) answerAddonInbox(ctx context.Context, in *addonAnswerInput) (*struct{}, error) {
	g, err := addonGrantee(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	if err := h.d.AddonGate.Inbox.Answer(g.Principal.IID, in.Lease, inbox.Answer(in.Body)); err != nil {
		return nil, localized(err, in.lang)
	}
	return &struct{}{}, nil
}

func (h *handlers) extendAddonInbox(ctx context.Context, in *addonExtendInput) (*addonExtendOutput, error) {
	g, err := addonGrantee(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	left, err := h.d.AddonGate.Inbox.Extend(ctx, g, in.Lease, time.Duration(min(in.Body.MS, longestExtendMS))*time.Millisecond)
	if err != nil {
		return nil, localized(err, in.lang)
	}
	out := &addonExtendOutput{}
	out.Body.DeadlineMS = left.Milliseconds()
	return out, nil
}

// longestExtendMS is the longest a lease of any lane may live (inbox.yaml, extend_max_ms). A lane
// cuts an extension to its own limit; one longer than all of them is cut before it is a duration,
// which it could overflow.
var longestExtendMS = func() (longest int64) {
	for _, lane := range spec.Lanes {
		longest = max(longest, int64(lane.ExtendMaxMS))
	}
	return longest
}()

func (h *handlers) ackAddonInbox(ctx context.Context, in *addonAckInput) (*addonAckOutput, error) {
	g, err := addonGrantee(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	at, err := h.d.AddonGate.Inbox.Ack(ctx, g, in.Body.Lane, in.Body.UpTo)
	if err != nil {
		return nil, localized(err, in.lang)
	}
	out := &addonAckOutput{}
	out.Body.UpTo = at
	return out, nil
}

// tellAddons has what the panel tells the addons by itself, a changed grant or saved settings, go
// to them now rather than at the next look of the control lane, seconds later. It follows the
// commit of the change.
func (h *handlers) tellAddons() {
	if control := h.d.AddonInstalls.Control; control != nil {
		control.Wake()
	}
}

// addonGrantee is the installation of an addon's request with the lanes of its grant.
func addonGrantee(ctx context.Context, lang spec.Lang) (inbox.Grantee, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return inbox.Grantee{}, v3auth.NewProblem(addonauth.CodeUnauthorized, lang)
	}
	return inbox.GranteeOf(p), nil
}
