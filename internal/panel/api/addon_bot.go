package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

// The bot of the service as the addon that holds it reads it (spec §8.2, addon_api.yaml): the
// admin's setup of the page «Telegram», with no token, no address of the Mini App and no chat of
// the admin's, and the link of a subscription, which the panel sends itself (§8.3).

// AddonBotButton is a button of the bot's main menu.
type AddonBotButton struct {
	ID     string `json:"id" doc:"Постоянный id кнопки"`
	Action string `json:"action" doc:"sub, devices, connect, renew, support, app, url или page"`
	Text   string `json:"text" doc:"Надпись, простой текст"`
	On     bool   `json:"on"`
	Row    bool   `json:"row" doc:"В одном ряду с предыдущей"`
	Icon   string `json:"icon,omitempty" doc:"id премиум-эмодзи перед надписью"`
	URL    string `json:"url,omitempty" doc:"Адрес кнопки url"`
	Page   string `json:"page,omitempty" doc:"Текст кнопки page: HTML Telegram с {переменными}"`
}

// AddonBotTexts are the texts of the bot, the built-in one where the admin wrote none. That of a
// new link is not here: the panel sends it.
type AddonBotTexts struct {
	Welcome    string `json:"welcome"`
	Main       string `json:"main"`
	Renew      string `json:"renew"`
	Expiring   string `json:"expiring"`
	Expired    string `json:"expired"`
	Traffic90  string `json:"traffic_90"`
	TrafficEnd string `json:"traffic_end"`
	Channel    string `json:"channel"`
	FreeButton string `json:"free_button" doc:"Надпись кнопки, простой текст"`
}

// AddonBotNotify says which notices the admin keeps on.
type AddonBotNotify struct {
	Expire3d   bool `json:"expire_3d"`
	Expire1d   bool `json:"expire_1d"`
	Expired    bool `json:"expired"`
	Traffic90  bool `json:"traffic_90"`
	Traffic100 bool `json:"traffic_100"`
}

// AddonBotNight is when the notices come without a sound.
type AddonBotNight struct {
	From int    `json:"from" doc:"С какого часа"`
	To   int    `json:"to" doc:"До какого часа"`
	TZ   string `json:"tz" doc:"Часовой пояс"`
}

// AddonBotChannel is the channel of the service.
type AddonBotChannel struct {
	Required bool   `json:"required" doc:"Без подписки на канал бот вместо меню показывает экран канала"`
	ID       *int64 `json:"id" doc:"null — канал задан именем, а не числом"`
	URL      string `json:"url" doc:"Ссылка, по которой вступают"`
}

// AddonBotConfig is the bot's setup for its holder.
type AddonBotConfig struct {
	Lang        string           `json:"lang" doc:"Язык бота: ru или en"`
	Menu        []AddonBotButton `json:"menu" doc:"Кнопки главного меню по порядку"`
	Texts       AddonBotTexts    `json:"texts" doc:"HTML Telegram с {переменными}"`
	Notify      AddonBotNotify   `json:"notify"`
	MiniApp     bool             `json:"mini_app" doc:"Mini App работает сейчас: включена и Telegram её откроет"`
	PromoButton bool             `json:"promo_button" doc:"Кнопка «Промокоды» работает сейчас"`
	CleanChat   bool             `json:"clean_chat" doc:"Удалять сообщения подписчика, чтобы в чате было одно меню"`
	QuietNight  *AddonBotNight   `json:"quiet_night" doc:"Часы без звука; null — выключены"`
	Channel     *AddonBotChannel `json:"channel" doc:"Канал сервиса; null — не задан"`
}

type addonBotConfigOutput struct{ Body AddonBotConfig }

type addonSubscriptionLinkInput struct {
	AddonHintLang
	Body struct {
		_    struct{} `additionalProperties:"true"`
		User int64    `json:"user" minimum:"1" doc:"id подписки"`
	}
}

const (
	// subscriptionLinkOp is the operation that sends a subscriber a message.
	subscriptionLinkOp = "send-subscription-link"
	// messagesBudget is the budget of the messages the holder sends of its own idea (budgets.yaml,
	// holder_counts: initiative_only).
	messagesBudget = "messages_per_day"
)

// botTag groups the operations of the bot's holder, a method each in the clients of the SDKs.
const botTag = "bot"

func (h *handlers) registerAddonBot() {
	tags, security := []string{botTag}, []map[string][]string{{}}
	huma.Register(h.api, huma.Operation{OperationID: "get-bot-config", Method: http.MethodGet, Path: "/api/v1/bot/config", Summary: "Настройки бота сервиса",
		Description: "Только на слушателе аддонов. Настройки страницы «Telegram» без токенов, адреса Mini App и чата админа.", Tags: tags, Security: security}, h.addonBotConfig)
	huma.Register(h.api, huma.Operation{OperationID: subscriptionLinkOp, Method: http.MethodPost, Path: "/api/v1/bot/subscription-link",
		Summary: "Отправить владельцу ссылку подписки",
		Description: "Только на слушателе аддонов. Сообщение отправляет панель, аддон ссылку не видит. Не чаще раза в минуту на подписку, иначе 429 `rate_limited` со значением `subscription_link`. " +
			"Тратит `messages_per_day`, кроме ответа в рамках апдейта или уведомления: с `Mikan-Interaction` владельца подписки, пока не исчерпаны их 30 вызовов. " +
			"Подписки нет, она без владельца или бот не может ему написать — один и тот же 404 `object_denied`. Бот выключен — 409 `bot_off`, Telegram не принял сообщение — 502 `tg_send_failed`.",
		Tags: tags, Security: security, DefaultStatus: http.StatusNoContent}, h.sendSubscriptionLink)
}

func (h *handlers) addonBotConfig(ctx context.Context, _ *struct{}) (*addonBotConfigOutput, error) {
	return &addonBotConfigOutput{Body: addonBotConfig(h.d.Telegram.Config(ctx), h.d.Telegram.MiniAppURL(ctx) != "")}, nil
}

// addonBotConfig is cfg for the bot's holder; miniApp: Telegram opens the Mini App now.
func addonBotConfig(cfg bottext.Config, miniApp bool) AddonBotConfig {
	texts := cfg.AllTexts()
	out := AddonBotConfig{Lang: cfg.Lang, Menu: make([]AddonBotButton, len(cfg.Buttons)), Notify: AddonBotNotify(cfg.Notify),
		Texts: AddonBotTexts{Welcome: bottext.Template(texts.Welcome), Main: bottext.Template(texts.Main), Renew: bottext.Template(texts.Renew),
			Expiring: bottext.Template(texts.Expiring), Expired: bottext.Template(texts.Expired), Traffic90: bottext.Template(texts.Traffic90),
			TrafficEnd: bottext.Template(texts.TrafficEnd), Channel: bottext.Template(texts.Channel), FreeButton: texts.FreeButton},
		MiniApp: miniApp, PromoButton: cfg.PromoButton && miniApp, CleanChat: cfg.CleanChat, Channel: addonBotChannel(cfg.Channel)}
	for i, b := range cfg.Buttons {
		out.Menu[i] = AddonBotButton{ID: b.ID, Action: b.Action, Text: b.Label, On: b.On, Row: b.Row, Icon: b.Icon, URL: b.URL}
		if b.Action == "page" {
			out.Menu[i].Page = bottext.Template(b.Text)
		}
	}
	if cfg.QuietNight {
		out.QuietNight = &AddonBotNight{From: bottext.NightFrom, To: bottext.NightTo, TZ: bottext.NightZone}
	}
	return out
}

func addonBotChannel(ch tgapi.Channel) *AddonBotChannel {
	if ch.Chat == "" {
		return nil
	}
	out := &AddonBotChannel{Required: ch.Required, URL: ch.Link()}
	if id, err := strconv.ParseInt(ch.Chat, 10, 64); err == nil {
		out.ID = &id
	}
	return out
}

// subscriptionLinkLimit names the rate of the links in a refusal (rate_limited's value): it is the
// panel's own, no budget of budgets.yaml.
const subscriptionLinkLimit = "subscription_link"

// linkEvery is how often the link of one subscription may be sent.
const linkEvery = time.Minute

func (h *handlers) sendSubscriptionLink(ctx context.Context, in *addonSubscriptionLinkInput) (*struct{}, error) {
	user, sends := in.Body.User, &h.d.AddonGate.links
	if wait := sends.take(user, h.d.Now()); wait > 0 {
		return nil, localized(v3auth.RateLimited(subscriptionLinkLimit, wait), in.lang)
	}
	// The message goes whether the addon waits for it or not, and its key is to remember that.
	err := h.d.Telegram.SendLink(context.WithoutCancel(ctx), user)
	if err == nil || errors.Is(err, botpanel.ErrLate) {
		// One that is late waits in the outbox: told as a failure, it would be sent again.
		return &struct{}{}, nil
	}
	sends.giveBack(user)
	switch {
	case errors.Is(err, botpanel.ErrNotLinked), errors.Is(err, botpanel.ErrBlocked):
		return nil, decisionProblem(addonauth.Decision{Code: addonauth.CodeObjectDenied, Status: http.StatusNotFound}, in.lang)
	case errors.Is(err, tgate.ErrOff):
		return nil, huma.Error409Conflict("bot_off")
	}
	h.d.Log.Warn("telegram: the link an addon asked for not sent", "user", user, "err", err)
	return nil, huma.Error502BadGateway("tg_send_failed")
}

// addonAnswers: the call has the link of a subscription sent to its owner within an update of his or a
// notice about him, as one of the calls that gave (holder.Credits): such a message costs nothing of
// messages_per_day, as one of the proxy does not (§8.2). Any other call, with an interaction of somebody
// else's too, is of the addon's own idea.
func (h *handlers) addonAnswers(ctx huma.Context, p v3auth.Principal, body []byte) (bool, error) {
	if ctx.Operation().OperationID != subscriptionLinkOp || !addonCallerOf(ctx.Context()).given {
		return false, nil
	}
	var in addonSubscriptionLinkInput
	if json.Unmarshal(body, &in.Body) != nil {
		return false, nil //nolint:nilerr // the schema refuses it
	}
	itx, err := h.d.AddonGate.Tokens.Interaction(ctx.Context(), p, addonInteractionToken(ctx))
	var refused *v3auth.Problem
	if errors.As(err, &refused) { // it has ended meanwhile
		return false, nil
	}
	if err != nil {
		return false, err
	}
	link, err := h.d.Store.Q.GetTgLink(ctx.Context(), in.Body.User)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && link.TgID == itx.TgID, err
}

// linkSends are the subscriptions whose link went within linkEvery, by when it did. The calls are
// few (mutations of §4.6), and those out of time go with each new one.
type linkSends struct {
	mu sync.Mutex
	at map[int64]time.Time
}

// take takes the turn of subscription user at now; more than zero: it has none yet, and how long
// to wait for it.
func (s *linkSends) take(user int64, now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.at, func(_ int64, at time.Time) bool { return now.Sub(at) >= linkEvery })
	if at, sent := s.at[user]; sent {
		return linkEvery - now.Sub(at)
	}
	if s.at == nil {
		s.at = map[int64]time.Time{}
	}
	s.at[user] = now
	return 0
}

// giveBack gives the turn of user back: nothing was sent.
func (s *linkSends) giveBack(user int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.at, user)
}
