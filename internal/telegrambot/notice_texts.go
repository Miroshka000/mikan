package telegrambot

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
)

// What a payment was for (the variable kind) where the words differ.
const (
	boughtPackage = "package"
	boughtDevice  = "device"
)

const topupApproved = "approved" // the variable status

// devicesUnlimited stands for the number of devices of a subscription that has no limit of them any more.
const devicesUnlimited = "∞"

// noticeValue is a variable of the notice's text, for HTML.
func (t *Turn) noticeValue(n *bot.Notice, name string) string {
	v := n.Vars[name]
	if v.Money != nil {
		return safe(t.W.Price(v.Money.Minor, v.Money.Currency))
	}
	return safe(v.Text)
}

// paidNotice thanks for a payment and says what it gave. The link of a new subscription is the
// panel's placeholder.
func paidNotice(t *Turn, n *bot.Notice) Screen {
	name, title := t.noticeValue(n, "name"), t.noticeValue(n, "title")
	switch kind := n.Vars["kind"].Text; {
	case kind == boughtPackage:
		return Screen{HTML: fmt.Sprintf(t.W.PaidPackage, title, name)}
	case kind == boughtDevice:
		return Screen{HTML: t.devicesLine(t.W.PaidDevice, n)}
	case n.Created != nil && *n.Created:
		return Screen{HTML: fmt.Sprintf(t.W.PaidNew, name, title, bottext.LinkPlaceholder("{link}", *n.User))}
	}
	return Screen{HTML: fmt.Sprintf(t.W.PaidRenew, name, t.noticeValue(n, "until"))}
}

// refundedNotice says that the money is back, and what is taken off for it.
func refundedNotice(t *Turn, n *bot.Notice) Screen {
	name, title := t.noticeValue(n, "name"), t.noticeValue(n, "title")
	switch kind := n.Vars["kind"].Text; {
	case n.User == nil:
		return Screen{HTML: fmt.Sprintf(t.W.RefundedGone, title)}
	case kind == boughtPackage:
		return Screen{HTML: fmt.Sprintf(t.W.RefundedPackage, title, name)}
	case kind == boughtDevice:
		return Screen{HTML: t.devicesLine(t.W.RefundedDevice, n)}
	case n.Disabled != nil && *n.Disabled:
		return Screen{HTML: fmt.Sprintf(t.W.RefundedNew, title, name)}
	}
	return Screen{HTML: fmt.Sprintf(t.W.RefundedRenew, title, name, t.noticeValue(n, "until"))}
}

// devicesLine fills a line about a place for a device: the name and how many there are now.
func (t *Turn) devicesLine(line string, n *bot.Notice) string {
	count := t.noticeValue(n, "device_limit")
	if count == "" {
		count = devicesUnlimited
	}
	return fmt.Sprintf(strings.Replace(line, "%d", "%s", 1), t.noticeValue(n, "name"), count)
}

// trialNotGivenNotice tells of a trial that was paid for twice: the admin gives the money back by
// hand, so it leads to the support.
func trialNotGivenNotice(t *Turn, n *bot.Notice) Screen {
	s := Screen{HTML: fmt.Sprintf(t.W.TrialNotGiven, t.noticeValue(n, "amount"))}
	if support := t.supportURL(); support != "" {
		s.Keyboard = &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: t.W.Support, URL: support}}}}
	}
	return s
}

// reminderOf is the admin's text name about the subscription, with the way to renew it.
func reminderOf(name TextName) func(*Turn, *bot.Notice) Screen {
	return func(t *Turn, n *bot.Notice) Screen {
		return Screen{HTML: t.reminder(name, n), Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{t.remindRow(n)}}}
	}
}

// trafficNotice is a reminder of traffic that runs out: the packages there are for this very
// subscription are a tap away. Renewing helps only once there is none left.
func trafficNotice(name TextName) func(*Turn, *bot.Notice) Screen {
	return func(t *Turn, n *bot.Notice) Screen {
		var rows [][]tgapi.Button
		if n.User != nil && n.PackageOffers != nil && *n.PackageOffers {
			rows = append(rows, []tgapi.Button{{Text: t.W.BuyTraffic, CallbackData: "xu:" + strconv.FormatInt(*n.User, 10)}})
		}
		if n.Type == noticeTraffic100 {
			rows = append(rows, t.remindRow(n))
		}
		s := Screen{HTML: t.reminder(name, n)}
		if rows != nil {
			s.Keyboard = &tgapi.Keyboard{InlineKeyboard: rows}
		}
		return s
	}
}

func (t *Turn) reminder(name TextName, n *bot.Notice) string {
	vars := make(map[string]string, len(n.Vars)+1)
	for v, value := range n.Vars {
		vars[v] = value.Text
	}
	vars["brand"] = t.Service.Brand
	var user int64
	if n.User != nil {
		user = *n.User
	}
	return t.Text(name, user, vars)
}

// remindRow is the button of the menu that renews, as the admin named it, for the subscription the
// notice tells of: another one of the account may be the one shown.
func (t *Turn) remindRow(n *bot.Notice) []tgapi.Button {
	btn := tgapi.Button{Text: "💳", CallbackData: "r"}
	if n.User != nil {
		btn.CallbackData = "ru:" + strconv.FormatInt(*n.User, 10)
	}
	if mb, there := t.Cfg.button("renew"); there {
		btn.Text, btn.IconCustomEmojiID = plain(mb.Text), mb.Icon
	}
	return []tgapi.Button{btn}
}

// topupNotice says that a top-up is on the balance, or why it is not.
func topupNotice(t *Turn, n *bot.Notice) Screen {
	if n.Vars["status"].Text == topupApproved {
		return Screen{HTML: fmt.Sprintf(t.W.TopupApproved, t.noticeValue(n, "amount"), t.noticeValue(n, "balance"))}
	}
	html := fmt.Sprintf(t.W.TopupRejected, t.noticeValue(n, "amount"))
	if reason := t.Words(WordsReason, n.Vars["reason"].Text); reason != "" {
		html += "\n" + reason
	}
	return Screen{HTML: html}
}

// movedNotice: the owner of the subscription let this account have it.
func movedNotice(t *Turn, n *bot.Notice) Screen {
	return Screen{HTML: fmt.Sprintf(t.W.TransferNotice, t.noticeValue(n, "name"))}
}

// keptNotice: the owner did not.
func keptNotice(t *Turn, _ *bot.Notice) Screen {
	return Screen{HTML: safe(t.W.TransferDeniedNew)}
}
