package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
)

const (
	retryPauseMax  = 30 * time.Second
	confirmTimeout = 3 * time.Second
)

// update has the fields of Telegram's the example reads. The field mikan is the SDK's.
type update struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		Chat chat   `json:"chat"`
		Text string `json:"text"`
	} `json:"message"`
	Callback *struct {
		ID   string `json:"id"`
		From chat   `json:"from"` // the bot's chat with someone has his id
		Data string `json:"data"`
	} `json:"callback_query"`
}

type chat struct {
	ID int64 `json:"id"`
}

// updates is the loop of getUpdates. An update is confirmed by the next request once it is handled,
// so one the addon has not got to comes again after a restart.
func (h *holder) updates(c *addon.Ctx) error {
	if h.tg.base == "" {
		return nil // the bot is another addon's; the SDK has written what is missing
	}
	var offset int64
	defer func() { h.confirm(c, offset) }()
	for failures := 0; c.Err() == nil; {
		var batch []json.RawMessage
		err := h.tg.call(c, "getUpdates", map[string]any{"offset": offset, "timeout": pollSeconds,
			"allowed_updates": []string{"message", "callback_query"}}, &batch)
		for _, raw := range batch {
			if c.Err() != nil {
				return nil
			}
			var id int64
			if id, err = h.take(raw); err != nil {
				break
			}
			offset = id + 1
		}
		if err == nil {
			failures = 0
			continue
		}
		if c.Err() != nil {
			return nil
		}
		c.Log.Warn("the updates do not come", "reason", err)
		if sleep(c, pauseAfter(err, failures)) != nil {
			return nil
		}
		failures++
	}
	return nil
}

// confirm tells of what is handled when the addon stops, as no request comes after it: these updates
// would come once more.
func (h *holder) confirm(c *addon.Ctx, offset int64) {
	if offset == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), confirmTimeout)
	defer cancel()
	if err := h.tg.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 0, "limit": 1}, nil); err != nil {
		c.Log.Warn("the last updates may come again", "reason", err)
	}
}

func pauseAfter(err error, failures int) time.Duration {
	pause := min(time.Second<<min(failures, 5), retryPauseMax)
	var refused *telegramError
	if errors.As(err, &refused) {
		pause = max(pause, refused.retryAfter)
	}
	return pause
}

// take handles an update. What goes wrong with one subscriber is told to him and is no error: the
// others wait for theirs.
func (h *holder) take(raw json.RawMessage) (id int64, err error) {
	var u update
	if err := json.Unmarshal(raw, &u); err != nil {
		return 0, err
	}
	c, err := h.addon.FromUpdate(raw)
	if err != nil {
		return 0, err
	}
	if c.Subject == nil {
		return u.ID, nil
	}
	var chatID int64
	switch {
	case u.Message != nil:
		chatID = u.Message.Chat.ID
		err = h.message(c, chatID, u.Message.Text)
	case u.Callback != nil:
		chatID = u.Callback.From.ID
		err = h.pressed(c, chatID, u.Callback.ID, u.Callback.Data)
	}
	if err != nil {
		c.Log.Warn("an update failed", "reason", err)
		if err := h.tg.send(c, message{ChatID: chatID, Text: failureText(codeOf(err))}); err != nil {
			c.Log.Warn("the subscriber is not told of the failure", "reason", err)
		}
	}
	return u.ID, nil
}

func (h *holder) message(c *addon.Ctx, chatID int64, text string) error {
	// The panel takes a code or a subscription address itself, and the update is a plain /start.
	if link := c.Subject.Link; link != nil {
		if err := h.tg.send(c, message{ChatID: chatID, Text: linkText(link)}); err != nil {
			return err
		}
		return h.showMenu(c, chatID)
	}
	command, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	if command == "/start" || command == "/menu" {
		return h.showMenu(c, chatID)
	}
	return h.tg.send(c, message{ChatID: chatID, Text: "Не понял. Откройте меню: /menu"})
}

func linkText(l *bot.Link) string {
	switch l.Result {
	case "linked":
		return "Подписка привязана."
	case "already":
		return "Эта подписка уже ваша."
	case "expired":
		return "Код привязки истёк. Попросите новый."
	case "invalid":
		return "Код привязки не подошёл."
	case "limit":
		return "К аккаунту привязано максимум подписок."
	case "asked":
		return "У подписки есть владелец. Мы спросили его, ответ придёт сюда."
	case "busy":
		return "Владельца уже спрашивают о другом аккаунте. Попробуйте через час."
	case "declined":
		return "Владелец недавно отказал. Попробуйте завтра."
	default: // of a later panel
		return "Привязать подписку не получилось."
	}
}

// The buttons of the example. A callback_data never starts with ~: those are the panel's own.
const (
	onMenu = "menu"
	onBuy  = "buy:"  // buy:<subscription, 0 for a new one>:<offer>
	onPay  = "pay:"  // pay:<subscription>:<offer>:<method>
	onLink = "link:" // link:<subscription>
)

func (h *holder) pressed(c *addon.Ctx, chatID int64, queryID, pressed string) error {
	// Answered first: the button shows a spinner until then.
	if err := h.tg.call(c, "answerCallbackQuery", map[string]string{"callback_query_id": queryID}, nil); err != nil {
		c.Log.Warn("a button is not answered", "reason", err)
	}
	action, args, _ := strings.Cut(pressed, ":")
	first, rest, _ := strings.Cut(args, ":")
	user, err := strconv.ParseInt(first, 10, 64)
	switch {
	case action+":" == onBuy && err == nil:
		return h.choose(c, chatID, user, rest)
	case action+":" == onPay && err == nil:
		offer, method, _ := strings.Cut(rest, ":")
		return h.pay(c, chatID, user, offer, method)
	case action+":" == onLink && err == nil:
		return h.sendLink(c, chatID, user)
	default: // the menu, or a button of an older version of the bot
		return h.showMenu(c, chatID)
	}
}

func failureText(code string) string {
	switch code {
	case "interaction_expired", "interaction_required":
		return "Меню устарело. Откройте его заново: /menu"
	case "account_refused":
		return "Сейчас это недоступно. Откройте меню: /menu"
	case "rate_limited", "budget_exhausted":
		return "Слишком много запросов. Попробуйте через минуту."
	default:
		return "Не получилось. Попробуйте чуть позже."
	}
}
