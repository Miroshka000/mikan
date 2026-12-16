package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Callback data of the example's own buttons. They never start with «~»: that
// prefix belongs to the panel's confirmations and the proxy refuses it (the addons-v3/bot docs).
const (
	cbMenu = "menu"
	cbBuy  = "buy:"  // buy:<offer>
	cbPay  = "pay:"  // pay:<offer>:<method>
	cbLink = "link:" // link:<subscription id>
)

func (b *bot) updatesLoop(ctx context.Context) error {
	var offset int64
	for attempt := 0; ; {
		updates, err := b.tg.getUpdates(ctx, offset, updatesTimeoutSec)
		if err != nil {
			if ctx.Err() != nil || isFatal(err) {
				return err
			}
			b.log.Warn("getUpdates failed", "err", err)
			if err := pause(ctx, attempt); err != nil {
				return err
			}
			attempt++
			continue
		}
		attempt = 0
		for _, u := range updates {
			b.handleUpdate(ctx, u)
			offset = u.UpdateID + 1
		}
	}
}

// handleUpdate never fails the loop: one subscriber's broken screen must not
// stop the bot for everybody else.
func (b *bot) handleUpdate(ctx context.Context, u update) {
	var err error
	switch {
	case u.Mikan == nil:
		// Without the mikan field there is no interaction, so the accounts API
		// is closed for this update; nothing useful can be answered.
		b.log.Info("update without mikan field", "update", u.UpdateID)
		return
	case u.Message != nil:
		err = b.handleMessage(ctx, u.Message, u.Mikan)
	case u.CallbackQuery != nil:
		err = b.handleCallback(ctx, u.CallbackQuery, u.Mikan)
	}
	if err != nil {
		b.reportFailure(ctx, u, err)
	}
}

func (b *bot) handleMessage(ctx context.Context, m *tgMessage, mk *mikanField) error {
	command, _, _ := strings.Cut(strings.TrimSpace(m.Text), " ")
	switch command {
	case "/start":
		return b.greet(ctx, m.Chat.ID, mk)
	case "/menu":
		return b.showMenu(ctx, m.Chat.ID, mk)
	default:
		return b.tg.send(ctx, outgoing{ChatID: m.Chat.ID, Text: "Не понял. Откройте меню: /menu"})
	}
}

// greet answers /start. If the subscriber sent a link code or a subscription
// address, the panel already linked it and left the outcome in mikan.link.
func (b *bot) greet(ctx context.Context, chatID int64, mk *mikanField) error {
	text := b.settings.get().Welcome
	if mk.Link != nil {
		text = linkOutcomeText(mk.Link) + "\n\n" + text
	}
	if err := b.tg.send(ctx, outgoing{ChatID: chatID, Text: text}); err != nil {
		return err
	}
	return b.showMenu(ctx, chatID, mk)
}

func linkOutcomeText(l *linkResult) string {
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
		// The panel itself asks the current owner and reports the outcome (the addons-v3/bot docs).
		return "У подписки есть владелец: мы спросили его, ответ придёт сюда."
	default:
		return "Привязка: " + l.Result
	}
}

func (b *bot) handleCallback(ctx context.Context, q *tgCallback, mk *mikanField) error {
	// Answer first: Telegram shows a spinner until then, whatever happens next.
	if err := b.tg.answerCallback(ctx, q.ID); err != nil {
		b.log.Warn("answerCallbackQuery failed", "err", err)
	}
	if q.Message == nil {
		return nil
	}
	chatID := q.Message.Chat.ID
	switch data := q.Data; {
	case data == cbMenu:
		return b.showMenu(ctx, chatID, mk)
	case strings.HasPrefix(data, cbBuy):
		return b.chooseMethod(ctx, chatID, mk, strings.TrimPrefix(data, cbBuy))
	case strings.HasPrefix(data, cbPay):
		offer, method, _ := strings.Cut(strings.TrimPrefix(data, cbPay), ":")
		return b.sendInvoice(ctx, chatID, mk, offer, method)
	case strings.HasPrefix(data, cbLink):
		user, err := strconv.ParseInt(strings.TrimPrefix(data, cbLink), 10, 64)
		if err != nil {
			return nil // a stale or foreign button: nothing to do
		}
		return b.sendSubLink(ctx, chatID, user)
	}
	return nil
}

// reportFailure tells the subscriber what to do and logs the machine code.
// Only the code and status go to the log: no texts, no tokens.
func (b *bot) reportFailure(ctx context.Context, u update, err error) {
	b.log.Warn("update failed", "update", u.UpdateID, "err", err)
	chatID := updateChat(u)
	if chatID == 0 || ctx.Err() != nil {
		return
	}
	if sendErr := b.tg.send(ctx, outgoing{ChatID: chatID, Text: failureText(err)}); sendErr != nil {
		b.log.Warn("failure notice not sent", "err", sendErr)
	}
}

func updateChat(u update) int64 {
	switch {
	case u.Message != nil:
		return u.Message.Chat.ID
	case u.CallbackQuery != nil && u.CallbackQuery.Message != nil:
		return u.CallbackQuery.Message.Chat.ID
	}
	return 0
}

func failureText(err error) string {
	var code string
	var problem *apiError
	var tgErr *botError
	switch {
	case errors.As(err, &problem):
		code = problem.Code
	case errors.As(err, &tgErr):
		code = tgErr.panelCode
	}
	switch code {
	case "interaction_expired", "interaction_required":
		return "Меню устарело. Откройте его заново: /menu"
	case "rate_limited", "budget_exhausted":
		return "Слишком много запросов. Попробуйте через минуту."
	default:
		return "Не получилось, попробуйте ещё раз чуть позже."
	}
}
