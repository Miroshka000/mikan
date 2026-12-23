package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/bot/chats"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

// The groups and channels an addon that holds the bot may publish in (spec §8.9, bot:chats). The admin
// grants each on the installation's card: the panel asks Telegram whether the chat is his and the bot may
// post there, and shows what the addon reads and could post to it. That is a change of the consent, so
// his own session alone makes it, with the password where the grant is crit with the chat.

const addonInstallChatsPath = addonInstallPath + "/chats"

// scopeBotChats is the scope the chats are granted for.
const scopeBotChats = "bot:chats"

// AddonBotChat is a chat granted to the addon, as the addon reads it.
type AddonBotChat struct {
	ID        int64     `json:"id" doc:"chat_id для методов отправки"`
	Type      string    `json:"type" enum:"group,supergroup,channel"`
	Title     string    `json:"title"`
	ThreadID  int64     `json:"thread_id,omitempty" doc:"Выданная тема форума: message_thread_id обязателен и равен ей. Нет — выдан весь чат"`
	GrantedAt time.Time `json:"granted_at"`
}

type addonBotChatsOutput struct {
	Body struct {
		Items []AddonBotChat `json:"items" doc:"Чаты, в которые аддон может писать сейчас, новые сверху"`
	}
}

// AddonChatCard is a chat by what Telegram says of it.
type AddonChatCard struct {
	ID       int64  `json:"id"`
	ThreadID int64  `json:"thread_id,omitempty" doc:"Тема форума; нет — весь чат"`
	Type     string `json:"type" enum:"group,supergroup,channel"`
	Title    string `json:"title" doc:"Название из Telegram, простой текст"`
	Username string `json:"username,omitempty" doc:"Публичное имя без @; нет — чат закрытый. Публичный чат может читать любой"`
	Members  *int64 `json:"members,omitempty" doc:"Сколько в нём участников; нет — Telegram не сказал"`
}

// AddonChatView is a chat of an installation for its admin.
type AddonChatView struct {
	AddonChatCard
	GrantedAt time.Time  `json:"granted_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty" doc:"Когда панель сама сняла выдачу"`
	Reason    string     `json:"reason,omitempty" enum:"migrated,bot_not_member,bot_cannot_post,closed_chat" doc:"Почему аддон сюда не пишет: migrated — группа стала супергруппой с другим id, bot_not_member — бота убрали, bot_cannot_post — боту запретили писать, closed_chat — чат занят самой панелью. Нет — выдача действует"`
}

type addonChatsOutput struct {
	Body struct {
		Chats []AddonChatView `json:"chats" doc:"Новые сверху, вместе с теми, где выдачу сняла панель"`
	}
}

// AddonChatRef is a chat as the admin names it.
type AddonChatRef struct {
	Chat     string `json:"chat" minLength:"1" maxLength:"256" doc:"Числовой id, @имя или ссылка t.me на чат или на сообщение в нём; ссылка-приглашение не подходит"`
	ThreadID int64  `json:"thread_id,omitempty" minimum:"0" doc:"Тема форума (message_thread_id): аддон сможет писать только в неё. 0 — весь чат"`
}

type addonChatCheckInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body AddonChatRef
}

// AddonChatCheck is what the admin confirms as he grants a chat.
type AddonChatCheck struct {
	Chat           AddonChatCard `json:"chat"`
	Reads          []AddonWords  `json:"reads" doc:"Что аддон читает и сможет отправить в этот чат, строка на право, как в парах окна согласия. Пусто — он не читает ничего, или панель не принимает его манифест и не знает этого: тогда danger — crit"`
	Danger         string        `json:"danger" enum:"low,sens,crit" doc:"Уровень прав аддона вместе с этим чатом"`
	RequiresReauth bool          `json:"requires_reauth" doc:"Выдать — с паролем и кодом 2FA, если она включена"`
	ChatSHA256     string        `json:"chat_sha256" doc:"Хэш показанного: с ним идёт выдача, другой — 409 permissions_changed"`
}

type addonChatCheckOutput struct{ Body AddonChatCheck }

type addonChatGrantInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		AddonChatRef
		ChatSHA256 string `json:"chat_sha256" pattern:"^[0-9a-f]{64}$" doc:"Из ответа проверки"`
		Password   string `json:"password,omitempty" maxLength:"256" doc:"Пароль админа, если requires_reauth"`
		TOTP       string `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения вместе с паролем, если включена 2FA"`
	}
}

type addonChatRevokeInput struct {
	IID    string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Chat   int64  `path:"chat" doc:"id чата"`
	Thread int64  `query:"thread" minimum:"0" doc:"Выданная тема; 0 — выдан весь чат"`
}

func (h *handlers) registerAddonChats() {
	huma.Register(h.api, huma.Operation{OperationID: "list-bot-chats", Method: http.MethodGet, Path: "/api/v1/bot/chats", Summary: "Чаты, выданные аддону",
		Description: "Только на слушателе аддонов. Группы и каналы, которые админ выдал этой установке; о выдаче и отзыве говорит элемент `grant.changed`.",
		Tags:        []string{"addon"}, Security: []map[string][]string{{}}}, h.listBotChats)
	op := sessionOps(tagAddonsV3)
	huma.Register(h.api, op("list-addon-install-chats", http.MethodGet, addonInstallChatsPath, "Чаты, выданные аддону", 0), h.listAddonChats)
	check := op("check-addon-install-chat", http.MethodPost, addonInstallChatsPath+"/check", "Проверить чат перед выдачей", 0)
	check.Description = "Панель спрашивает Telegram от имени бота сервиса и ничего не меняет. Бот должен состоять в чате с правом писать, а Telegram-аккаунт админа — чат его уведомлений или личность, " +
		"привязанная для входа, — быть создателем или администратором. Иначе 400 `chat_not_owned` с причиной. Чаты, которыми пользуется сама панель, не выдаются. " +
		"Без права `bot:chats` у аддона — 409 `chats_not_given`, бот выключен — 409 `bot_off`, Telegram не ответил — 502 `tg_unreachable`."
	huma.Register(h.api, check, h.checkAddonChat)
	grant := op("grant-addon-install-chat", http.MethodPost, addonInstallChatsPath, "Выдать аддону чат", http.StatusNoContent)
	grant.Description = "Панель проверяет чат заново. Чат, права аддона или их уровень уже не те, что показала проверка, — 409 `permissions_changed`. Уровень `crit` — с паролем и кодом 2FA. " +
		"Пока одобренное обновление не заработало, чаты не выдаются: 409 `update_waiting`."
	huma.Register(h.api, grant, h.grantAddonChat)
	revoke := op("revoke-addon-install-chat", http.MethodDelete, addonInstallChatsPath+"/{chat}", "Отозвать чат у аддона", http.StatusNoContent)
	revoke.Description = "Действует со следующего запроса аддона. Чат, выдачу которого сняла сама панель, просто уходит из списка."
	huma.Register(h.api, revoke, h.revokeAddonChat)
}

func (h *handlers) listBotChats(ctx context.Context, in *AddonHintLang) (*addonBotChatsOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	open, err := h.d.AddonChats.Open(ctx, p.IID)
	if err != nil {
		return nil, err
	}
	out := &addonBotChatsOutput{}
	out.Body.Items = make([]AddonBotChat, len(open))
	for i, c := range open {
		out.Body.Items[i] = AddonBotChat{ID: c.ID, Type: c.Type, Title: c.Title, ThreadID: c.Thread, GrantedAt: c.GrantedAt.UTC()}
	}
	return out, nil
}

func (h *handlers) listAddonChats(ctx context.Context, in *addonInstallInput) (*addonChatsOutput, error) {
	if _, err := h.addonCard(ctx, in.IID); err != nil {
		return nil, err
	}
	granted, err := h.d.AddonChats.List(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	out := &addonChatsOutput{}
	out.Body.Chats = make([]AddonChatView, len(granted))
	for i, c := range granted {
		out.Body.Chats[i] = AddonChatView{AddonChatCard: chatCard(c), GrantedAt: c.GrantedAt.UTC(), RevokedAt: timeOrNil(c.RevokedAt), Reason: c.Reason}
	}
	return out, nil
}

func (h *handlers) checkAddonChat(ctx context.Context, in *addonChatCheckInput) (*addonChatCheckOutput, error) {
	if err := requireOwner(ctx, "chat"); err != nil {
		return nil, err
	}
	look, err := h.lookAtChat(ctx, in.IID, in.Body)
	if err != nil {
		return nil, chatRefusal(err)
	}
	return &addonChatCheckOutput{Body: look.view}, nil
}

func (h *handlers) grantAddonChat(ctx context.Context, in *addonChatGrantInput) (*struct{}, error) {
	if err := requireOwner(ctx, "chat"); err != nil {
		return nil, err
	}
	look, err := h.lookAtChat(ctx, in.IID, in.Body.AddonChatRef)
	if err == nil && look.view.ChatSHA256 != in.Body.ChatSHA256 {
		err = v3auth.ErrStale
	}
	if err != nil {
		return nil, chatRefusal(err)
	}
	if err := h.confirmDanger(ctx, look.danger, in.Body.Password, in.Body.TOTP); err != nil {
		return nil, err
	}
	return nil, chatRefusal(h.d.AddonChats.Grant(ctx, in.IID, look.rev, look.chat, sessionOf(ctx).AdminID))
}

func (h *handlers) revokeAddonChat(ctx context.Context, in *addonChatRevokeInput) (*struct{}, error) {
	if err := requireOwner(ctx, "chat"); err != nil {
		return nil, err
	}
	return nil, chatRefusal(h.d.AddonChats.Revoke(ctx, in.IID, in.Chat, in.Thread, sessionOf(ctx).AdminID))
}

// chatLook is a chat the admin looks at beside the grant of the addon.
type chatLook struct {
	chat   v3store.ChatGrant
	rev    int64 // of the grant
	danger spec.Danger
	view   AddonChatCheck
}

// lookAtChat asks Telegram of the chat and works out what the grant of iid is with it.
func (h *handlers) lookAtChat(ctx context.Context, iid string, ref AddonChatRef) (chatLook, error) {
	card, err := h.d.AddonGrants.Card(ctx, h.d.Store.Q, iid)
	if err != nil {
		return chatLook{}, err
	}
	if card.Install.Grant == nil {
		return chatLook{}, v3auth.ErrNotFound
	}
	if err := h.mayRaise(card.Install); err != nil {
		return chatLook{}, err
	}
	if _, given := card.Install.Grant.Permissions[scopeBotChats]; !given {
		return chatLook{}, errChatsNotGiven
	}
	look := chatLook{rev: card.Install.Grant.Rev}
	if look.chat, err = h.d.AddonChats.Check(ctx, ref.Chat, ref.ThreadID, sessionOf(ctx).AdminID); err != nil {
		return chatLook{}, err
	}
	card.Install.PublicChats = card.Install.PublicChats || look.chat.Username != ""
	terms, err := currentTerms(card, time.Time{})
	if err != nil {
		return chatLook{}, err
	}
	reads, err := terms.Reads()
	if err != nil {
		return chatLook{}, err
	}
	look.danger = terms.Danger()
	look.view = AddonChatCheck{Chat: chatCard(look.chat), Reads: make([]AddonWords, len(reads)), Danger: look.danger.String(), RequiresReauth: look.danger >= spec.DangerCrit}
	for i, line := range reads {
		look.view.Reads[i] = addonWords(line)
	}
	look.view.ChatSHA256, err = look.sum(iid)
	return look, err
}

// sum is the hash of what the admin is shown, for his approval to be of that and nothing else: the chat
// by its number, whatever its name leads to by then, and the grant by its rev. How many members the chat
// has changes by itself.
func (l chatLook) sum(iid string) (string, error) {
	shown := l.view
	shown.Chat.Members = nil
	b, err := json.Marshal(struct {
		IID   string
		Rev   int64
		Shown AddonChatCheck
	}{iid, l.rev, shown})
	if err != nil {
		return "", fmt.Errorf("the hash of a chat: %w", err)
	}
	return secure.SHA256Hex(string(b)), nil
}

func chatCard(c v3store.ChatGrant) AddonChatCard {
	return AddonChatCard{ID: c.ID, ThreadID: c.Thread, Type: c.Type, Title: c.Title, Username: c.Username, Members: c.Members}
}

// errChatsNotGiven: the addon has no bot:chats, so there is nothing to grant a chat for.
var errChatsNotGiven = errors.New("api: the addon does not hold bot:chats")

// chatRefusal is err as the admin's API answers it for a chat.
func chatRefusal(err error) error {
	var unfit *chats.NotOwnedError
	var refused *tgapi.APIError
	switch {
	case errors.As(err, &unfit):
		code := string(addonauth.CodeChatNotOwned)
		return huma.Error400BadRequest(code, &huma.ErrorDetail{Location: spec.Errors[code].Value, Message: code, Value: string(unfit.Reason)})
	case errors.Is(err, chats.ErrRef):
		return fieldErr("body.chat", "chat_ref")
	case errors.Is(err, chats.ErrNoTopics):
		return fieldErr("body.thread_id", "chat_no_topics")
	case errors.Is(err, errChatsNotGiven):
		return huma.Error409Conflict("chats_not_given")
	case errors.Is(err, tgate.ErrOff):
		return huma.Error409Conflict("bot_off")
	case errors.Is(err, tgapi.ErrUnreachable), errors.Is(err, context.DeadlineExceeded), errors.As(err, &refused):
		return huma.Error502BadGateway("tg_unreachable")
	}
	return answerRefusal(err)
}
