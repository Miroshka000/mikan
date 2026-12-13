package tgbot

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/textutil"
	"mikan/internal/tgapi"
)

// night: automatic notices then come without a sound. Most users live on Moscow time;
// a notice at 3 a.m. with a ring is how a bot gets reported as spam.
func night(t time.Time) bool {
	h := t.In(textutil.Zone).Hour()
	return h >= 22 || h < 9
}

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

// noticeMessage is a notice of kind about u, as the admin worded it, with its buttons.
func (b *Bot) noticeMessage(ctx context.Context, cfg Config, w *words, u model.User, kind string, now time.Time) (string, *tgapi.Keyboard) {
	var tpl string
	switch kind {
	case "expire_3d", "expire_1d":
		tpl = pick(cfg.Texts.Expiring, w.expiring)
	case "expired":
		tpl = pick(cfg.Texts.Expired, w.expired)
	case "traffic_90":
		tpl = pick(cfg.Texts.Traffic90, w.traffic90)
	case "traffic_100":
		tpl = pick(cfg.Texts.TrafficEnd, w.trafficEnd)
	}
	text := render(tpl, b.vars(ctx, w, u, now))
	var rows [][]tgapi.Button
	// Traffic running out: the packages there are for this subscription, a tap away.
	if kind == "traffic_90" || kind == "traffic_100" {
		if len(b.packageOffers(ctx, u.ID)) > 0 {
			rows = append(rows, []tgapi.Button{{Text: w.buyTraffic, CallbackData: "xu:" + strconv.FormatInt(u.ID, 10)}})
		}
	}
	if kind != "traffic_90" {
		rows = append(rows, []tgapi.Button{{Text: labelOf(cfg, "renew", "💳"), IconCustomEmojiID: iconOf(cfg, "renew"), CallbackData: "r"}})
	}
	var kb *tgapi.Keyboard
	if len(rows) > 0 {
		kb = &tgapi.Keyboard{InlineKeyboard: rows}
	}
	return text, kb
}

// ReissuedMessage tells the owner of u that the admin issued u a new link: the admin's text
// (or the built-in one) with the link u has now, and the subscription page's button while the
// bot shows the Mini App. The panel sends it itself, so it is built here from be alone. silent:
// at night it comes without a sound, as the notices do.
func ReissuedMessage(ctx context.Context, be Backend, log *slog.Logger, cfg Config, u model.User, now time.Time) (text string, kb *tgapi.Keyboard, silent bool) {
	w := wordsFor(cfg.Lang)
	tpl := pick(cfg.Texts.Reissued, w.reissued)
	// The old link no longer works and the message is there to hand the new one over: an
	// admin's text that leaves it out gets it at the end.
	if !strings.Contains(tpl, "{link}") {
		tpl += "\n\n`{link}`"
	}
	text = render(tpl, varsOf(ctx, be, log, w, u, now))
	if url := MiniAppURL(ctx, be, cfg); url != "" {
		kb = &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: labelOf(cfg, "app", w.openPage), IconCustomEmojiID: iconOf(cfg, "app"), WebApp: &tgapi.WebApp{URL: url}}}}}
	}
	return text, kb, cfg.QuietNight && night(now)
}
