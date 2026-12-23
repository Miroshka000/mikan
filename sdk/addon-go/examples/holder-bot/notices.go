package main

import (
	"errors"
	"regexp"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
)

const paid = "payment.paid"

// notice writes out a notice of the panel and sends it. An error brings the notice again, so what
// follows the message to the subscriber gives none: he would get the message twice.
func (h *holder) notice(c *addon.Ctx, n *bot.Notice) error {
	text := noticeText(n)
	if text == "" {
		return nil // of a later panel
	}
	if n.Type == paid && is(n.Created) && n.User != nil {
		text += "\n\nСсылка подписки:\n" + placeholder("sub_link", *n.User)
	}
	err := h.tg.send(c, message{ChatID: n.TgID, Text: text, Keyboard: &keyboard{[][]button{{{Text: noticeButton(n), Callback: onMenu}}}}})
	var refused *telegramError
	if errors.As(err, &refused) && refused.final() {
		return addon.Fail("not_sent", false, err) // he has blocked the bot, for one
	}
	if err != nil || n.Type != paid {
		return err
	}
	if err := h.tellStaff(c, n); err != nil {
		c.Log.Warn("the staff is not told of a payment", "reason", err)
	}
	if c.Subject == nil {
		return nil
	}
	if err := h.showMenu(c, n.TgID); err != nil {
		c.Log.Warn("no menu after a payment", "reason", err)
	}
	return nil
}

// noticeText goes by the fields where the text depends on what has happened: the variables are
// words for the text alone. The words of the admin are in get-bot-config, for a bot that wants them.
func noticeText(n *bot.Notice) string {
	template := map[string]string{
		paid:                         "Оплата {amount} прошла: {title}. Подписка «{name}» действует до {until}.",
		"payment.refunded":           "Платёж {amount} возвращён.",
		"trial.not_given":            "Пробный период выдать не удалось. Деньги вернёт администратор, напишите в поддержку.",
		"user.expiring":              "Подписка «{name}» закончится {until}, осталось: {days}.",
		"user.expired":               "Подписка «{name}» закончилась.",
		"traffic.90":                 "Подписка «{name}»: израсходовано {used} из {limit}.",
		"traffic.100":                "Подписка «{name}»: трафик закончился. Обновится {reset}.",
		"balance.topup":              "Баланс пополнен на {amount}. Сейчас на нём {balance}.",
		"account.transfer.confirmed": "Подписка «{name}» теперь ваша.",
		"account.transfer.declined":  "Владелец не отдал подписку «{name}».",
	}[n.Type]
	switch {
	case n.Type == "balance.topup" && n.Vars["status"].Text == "rejected":
		template = "Пополнение на {amount} отклонено. {reason}"
	// The same two types answer the question about an unlinking. State is there when the
	// subscription is the subscriber's after the answer.
	case n.Type == "account.transfer.confirmed" && n.State == nil:
		template = "Подписка «{name}» отвязана."
	case n.Type == "account.transfer.declined" && n.State != nil:
		template = "Подписка «{name}» осталась у вас."
	}
	return strings.TrimSpace(fill(template, n.Vars))
}

func noticeButton(n *bot.Notice) string {
	if is(n.PackageOffers) {
		return "Докупить трафик"
	}
	return "Меню"
}

var variable = regexp.MustCompile(`\{[a-z_]+\}`)

// fill puts the variables in place of {name}. One the notice does not have leaves nothing.
func fill(template string, vars map[string]bot.Var) string {
	return variable.ReplaceAllStringFunc(template, func(found string) string {
		v := vars[strings.Trim(found, "{}")]
		if v.Money != nil {
			return moneyText(*v.Money)
		}
		return v.Text
	})
}

func is(flag *bool) bool { return flag != nil && *flag }
