package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// notice is the body of a bot.notice item (the addons-v3/bot docs): text variables the panel
// computed and the subscription's machine fields, never a payment id or a payment method.
// Account and Interaction come together, only with notices about the subscriber's own action.
type notice struct {
	Type          string                     `json:"type"`
	TgID          int64                      `json:"tg_id"`
	User          int64                      `json:"user"`
	Account       string                     `json:"account"`
	Interaction   string                     `json:"interaction"`
	TariffID      int64                      `json:"tariff_id"`
	State         string                     `json:"state"`
	ExpiresAt     string                     `json:"expires_at"`
	Vars          map[string]json.RawMessage `json:"vars"`
	PackageOffers bool                       `json:"package_offers"`
}

// Texts per notice type; {var} is replaced with the panel's variables. A real
// bot would take them from GET /api/v1/bot/config, where the admin edits them.
var noticeTemplates = map[string]string{
	"payment.paid":               "Оплата {amount} прошла. Подписка «{name}» действует до {until}.",
	"payment.refunded":           "Платёж {amount} возвращён.",
	"trial.not_given":            "Пробный период выдать не удалось. Деньги вернёт администратор, напишите в поддержку.",
	"user.expiring":              "Подписка «{name}» закончится через {days} дн. ({until}).",
	"user.expired":               "Подписка «{name}» закончилась.",
	"traffic.90":                 "Израсходовано 90% трафика: {used} из {limit}.",
	"traffic.100":                "Трафик закончился: {used} из {limit}. Обновится {reset}.",
	"balance.topup":              "Баланс пополнен на {amount}.",
	"account.transfer.confirmed": "Владелец согласился: подписка «{name}» теперь ваша.",
	"account.transfer.declined":  "Владелец отказался передавать подписку «{name}».",
}

func (b *bot) handleNotice(ctx context.Context, raw json.RawMessage) error {
	var n notice
	if err := json.Unmarshal(raw, &n); err != nil {
		return fmt.Errorf("notice body: %w", err)
	}
	template, ok := noticeTemplates[n.Type]
	if !ok {
		b.log.Info("notice type not handled", "type", n.Type)
		return nil
	}
	msg := outgoing{ChatID: n.TgID, Text: fillVars(template, n.Vars), ReplyMarkup: noticeButtons(n)}
	if err := b.tg.send(ctx, msg); err != nil {
		return err
	}
	b.afterNotice(ctx, n)
	return nil
}

// afterNotice does the optional follow-ups. They are best effort: failing
// them must not redeliver the notice and repeat the message to the subscriber.
func (b *bot) afterNotice(ctx context.Context, n notice) {
	if n.Type != "payment.paid" {
		return
	}
	staffText := fillVars("Новая оплата: {tariff}, {amount}.", n.Vars)
	if err := b.postToStaff(ctx, staffText); err != nil {
		b.log.Warn("staff post failed", "err", err)
	}
	if n.Interaction == "" || n.Account == "" {
		return
	}
	mk := &mikanField{Account: n.Account, Interaction: n.Interaction}
	if err := b.showMenu(ctx, n.TgID, mk); err != nil {
		b.log.Warn("menu after payment failed", "err", err)
	}
}

func noticeButtons(n notice) *inlineKeyboard {
	switch n.Type {
	case "user.expiring", "user.expired", "traffic.100":
		label := "Продлить"
		if n.Type == "traffic.100" && n.PackageOffers {
			label = "Докупить трафик"
		}
		return &inlineKeyboard{Rows: [][]button{{{Text: label, CallbackData: cbMenu}}}}
	}
	return nil
}

// fillVars substitutes {name} with a variable. A variable is a string, a
// number or money {minor, currency, exp}; unknown ones stay visible as is,
// which is easier to notice in testing than an empty gap.
func fillVars(template string, vars map[string]json.RawMessage) string {
	pairs := make([]string, 0, 2*len(vars))
	for name, raw := range vars {
		pairs = append(pairs, "{"+name+"}", varText(raw))
	}
	return strings.NewReplacer(pairs...).Replace(template)
}

func varText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var m money
	if json.Unmarshal(raw, &m) == nil && m.Currency != "" {
		return m.String()
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		if i, err := n.Int64(); err == nil {
			return strconv.FormatInt(i, 10)
		}
		return n.String()
	}
	return string(raw)
}
