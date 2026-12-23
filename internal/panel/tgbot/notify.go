package tgbot

import (
	"context"
	"strconv"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/tgapi"
)

// noticeKind is the kind of notice an event names; days is the user.expiring event's.
func noticeKind(typ string, days int) string {
	switch typ {
	case events.UserExpired:
		return "expired"
	case events.Traffic90:
		return "traffic_90"
	case events.Traffic100:
		return "traffic_100"
	}
	if days == 1 {
		return "expire_1d"
	}
	return "expire_3d"
}

// noticeOn: the admin's switch of the kind is on. The panel tells of every notice, as its events
// are for the webhooks and the other addons too.
func noticeOn(n bottext.Notify, kind string) bool {
	switch kind {
	case "expire_3d":
		return n.Expire3d
	case "expire_1d":
		return n.Expire1d
	case "expired":
		return n.Expired
	case "traffic_90":
		return n.Traffic90
	}
	return n.Traffic100
}

// noticeMessage is a notice of kind about u, as the admin worded it, with its buttons.
func (b *Bot) noticeMessage(ctx context.Context, cfg bottext.Config, w *bottext.WordTable, u model.User, kind string, now time.Time) (string, *tgapi.Keyboard) {
	var text string
	texts := cfg.AllTexts()
	switch kind {
	case "expire_3d", "expire_1d":
		text = texts.Expiring
	case "expired":
		text = texts.Expired
	case "traffic_90":
		text = texts.Traffic90
	case "traffic_100":
		text = texts.TrafficEnd
	}
	text = bottext.Render(text, b.vars(ctx, w, u, now))
	var rows [][]tgapi.Button
	// Traffic running out: the packages there are for this subscription, a tap away.
	if kind == "traffic_90" || kind == "traffic_100" {
		if len(b.packageOffers(ctx, u.ID)) > 0 {
			rows = append(rows, []tgapi.Button{{Text: w.BuyTraffic, CallbackData: "xu:" + strconv.FormatInt(u.ID, 10)}})
		}
	}
	if kind != "traffic_90" {
		rows = append(rows, []tgapi.Button{{Text: cfg.LabelOf("renew", "💳"), IconCustomEmojiID: cfg.IconOf("renew"), CallbackData: "r"}})
	}
	var kb *tgapi.Keyboard
	if len(rows) > 0 {
		kb = &tgapi.Keyboard{InlineKeyboard: rows}
	}
	return text, kb
}
