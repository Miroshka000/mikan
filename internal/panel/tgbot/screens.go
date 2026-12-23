package tgbot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
)

// Callback data: m main, s subscription, d devices, dc:<id> confirm unbind, du:<id>
// unbind, c connect, r renew, p:<button> the admin's page, w switch list, u:<user> show
// that subscription, rm confirm removing it from the account, rd:<user> remove it, rl
// confirm a new link, rn:<user> issue it (reissue.go).

// screen renders what the chat sees for a press: text (HTML) and buttons.
func (b *Bot) screen(ctx context.Context, cfg bottext.Config, chat int64, data, notice string) (string, *tgapi.Keyboard) {
	w := bottext.Words(cfg.Lang)
	cmd, arg, _ := strings.Cut(data, ":")
	// The channel stands in front of every screen but paying (ungated). Asked here, as the
	// screen is drawn: off the update loop, a slow Telegram holds up this chat only.
	switch {
	case cmd == "gc":
		if !b.passes(ctx, cfg, chat, true) {
			return b.gateScreen(ctx, cfg, w, w.ChannelNotYet)
		}
		cmd = "m"
	case !ungated[cmd] && !b.passes(ctx, cfg, chat, false):
		return b.gateScreen(ctx, cfg, w, notice)
	}
	list, u, ok := b.subs(ctx, chat)
	if text, kb, drawn := b.accountScreen(ctx, cfg, w, chat, cmd, arg, notice); drawn {
		return text, kb
	}
	if !ok {
		return b.welcome(ctx, cfg, w, chat, notice)
	}
	now := b.d.Now()
	v := &subView{cfg: cfg, w: w, chat: chat, list: list, u: u, notice: notice, now: now, vars: b.vars(ctx, w, u, now),
		back: []tgapi.Button{{Text: w.Back, CallbackData: "m"}}}
	return b.subScreen(ctx, v, cmd, arg)
}

// accountScreen draws the screens an account has with or without a subscription: the balance,
// buying a new subscription, the trial and the free plan. drawn is false for any other.
func (b *Bot) accountScreen(ctx context.Context, cfg bottext.Config, w *bottext.WordTable, chat int64, cmd, arg, notice string) (text string, kb *tgapi.Keyboard, drawn bool) {
	switch cmd {
	case "bl", "bt", "ba", "bx":
		text, kb = b.balanceScreen(ctx, w, chat, cmd, notice)
		return text, kb, true
	}
	if b.canBuyNew(ctx) {
		switch cmd {
		case "b":
			text, kb = b.shopList(ctx, w, w.BuyTitle, "tn", notice, []tgapi.Button{{Text: w.Back, CallbackData: "m"}})
			return text, kb, true
		case "tn":
			text, kb = b.shopTariff(ctx, w, arg, "tn", "pn", nil, shopBack(w, "tn", arg, "b"))
			return text, kb, true
		case "pn":
			id, _, _ := strings.Cut(arg, ":")
			text, kb = b.shopInvoice(ctx, w, chat, 0, arg, []tgapi.Button{{Text: w.Back, CallbackData: "tn:" + id}})
			return text, kb, true
		}
	}
	switch cmd {
	case "tr":
		text, kb = b.takeTrial(ctx, w, chat)
	case "tp":
		text, kb = b.trialInvoice(ctx, w, chat, arg)
	case "fp":
		text, kb = b.takeFree(ctx, cfg, w, chat)
	default:
		return "", nil, false
	}
	return text, kb, true
}

// subView is what the screens of the subscription the chat shows are drawn from.
type subView struct {
	cfg    bottext.Config
	w      *bottext.WordTable
	chat   int64
	list   []model.User // the account's subscriptions
	u      model.User   // the one shown
	notice string
	now    time.Time
	vars   map[string]string
	back   []tgapi.Button
}

// withNotice is the text of a screen with the notice on top.
func (v *subView) withNotice(text string) string {
	if v.notice != "" {
		return html.EscapeString(v.notice) + "\n\n" + text
	}
	return text
}

// subScreen draws a screen of the subscription shown; the main menu when cmd is none of them.
func (b *Bot) subScreen(ctx context.Context, v *subView, cmd, arg string) (string, *tgapi.Keyboard) {
	w, u := v.w, v.u
	switch cmd {
	case "t":
		return b.shopTariff(ctx, w, arg, "t", "py", &u, shopBack(w, "t", arg, "r"))
	case "py":
		id, _, _ := strings.Cut(arg, ":")
		return b.shopInvoice(ctx, w, v.chat, u.ID, arg, []tgapi.Button{{Text: w.Back, CallbackData: "t:" + id}})
	case "s":
		return b.detailsScreen(ctx, v)
	case "rm":
		// The id goes with the button: a tap after switching subscriptions removes the
		// one that was asked about, not the one shown now.
		return v.withNotice(html.EscapeString(fmt.Sprintf(w.ConfirmRemove, nameOf(u)))), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{
			{{Text: w.YesRemove, CallbackData: "rd:" + strconv.FormatInt(u.ID, 10)}, {Text: w.Cancel, CallbackData: "s"}}}}
	case "rl":
		text, kb, ok := b.reissueConfirm(ctx, w, u)
		if !ok {
			// Stale button: the subscription screen says why there is none now.
			return b.screen(ctx, v.cfg, v.chat, "s", text)
		}
		return v.withNotice(text), kb
	case "x", "xk", "xp":
		return b.trafficShop(ctx, w, v.chat, u, cmd, arg, v.notice)
	case "e", "ep":
		return b.extraDevice(ctx, w, v.chat, u, cmd, arg, v.notice)
	case "d", "dc":
		id, _ := strconv.ParseInt(arg, 10, 64)
		return b.devices(ctx, w, u, cmd, id, v.notice, v.now)
	case "c":
		return b.connectScreen(ctx, v)
	case "r":
		return b.renewScreen(ctx, v)
	case "p":
		for _, btn := range v.cfg.Buttons {
			if btn.Action == "page" && btn.ID == arg {
				return v.withNotice(bottext.Render(btn.Text, v.vars)), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{v.back}}
			}
		}
	case "w":
		return b.switchScreen(ctx, v)
	}
	return v.withNotice(bottext.Render(v.cfg.AllTexts().Main, v.vars)), b.menu(ctx, v.cfg, w, v.chat, len(v.list))
}

// detailsScreen is "s": the subscription and what may be done with it.
func (b *Bot) detailsScreen(ctx context.Context, v *subView) (string, *tgapi.Keyboard) {
	w, u := v.w, v.u
	lines := []string{"<b>" + html.EscapeString(fmt.Sprintf(w.SubTitle, nameOf(u))) + "</b>", html.EscapeString(v.vars["state"]), "",
		"📅 " + html.EscapeString(v.vars["term"]), "📦 " + html.EscapeString(v.vars["traffic"])}
	for _, p := range b.poolLines(ctx, w, u.ID) {
		lines = append(lines, "📦 "+html.EscapeString(p))
	}
	if r := v.vars["reset"]; r != "" {
		lines = append(lines, html.EscapeString(fmt.Sprintf(w.Resets, r)))
	}
	lines = append(lines, "📱 "+html.EscapeString(v.vars["devices"]))
	newLink, linkLine := b.reissueRow(ctx, w, u)
	if linkLine != "" {
		lines = append(lines, linkLine)
	}
	rows := [][]tgapi.Button{}
	if offers := b.packageOffers(ctx, u.ID); len(offers) > 0 {
		rows = append(rows, []tgapi.Button{{Text: w.BuyTraffic, CallbackData: "x"}})
	}
	if _, _, ok := b.deviceOffer(ctx, u.ID); ok {
		rows = append(rows, []tgapi.Button{{Text: w.BuyDevice, CallbackData: "e"}})
	}
	if newLink != nil {
		rows = append(rows, []tgapi.Button{*newLink})
	}
	rows = append(rows, []tgapi.Button{{Text: w.RemoveSub, CallbackData: "rm"}})
	return v.withNotice(strings.Join(lines, "\n")), &tgapi.Keyboard{InlineKeyboard: append(rows, v.back)}
}

// connectScreen is "c": the subscription's address and how to add it to an app.
func (b *Bot) connectScreen(ctx context.Context, v *subView) (string, *tgapi.Keyboard) {
	text := "<b>" + v.w.ConnectTitle + "</b>\n\n" + fmt.Sprintf(v.w.ConnectText, html.EscapeString(b.subURL(ctx, v.u)))
	rows := [][]tgapi.Button{}
	if btn, ok := b.pageButton(ctx, v.cfg, v.w.OpenPage); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	return v.withNotice(text), &tgapi.Keyboard{InlineKeyboard: append(rows, v.back)}
}

// renewScreen is "r": the tariffs to renew with, or the admin's text while none is sold.
func (b *Bot) renewScreen(ctx context.Context, v *subView) (string, *tgapi.Keyboard) {
	if offers, _ := b.offers(ctx); len(offers) > 0 {
		text, kb := b.shopList(ctx, v.w, fmt.Sprintf(v.w.RenewTitle, nameOf(v.u)), "t", v.notice, nil)
		if btn, ok := b.supportButton(ctx, v.cfg, v.w); ok {
			kb.InlineKeyboard = append(kb.InlineKeyboard, []tgapi.Button{btn})
		}
		kb.InlineKeyboard = append(kb.InlineKeyboard, v.back)
		return text, kb
	}
	rows := [][]tgapi.Button{}
	if btn, ok := b.supportButton(ctx, v.cfg, v.w); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	return v.withNotice(bottext.Render(v.cfg.AllTexts().Renew, v.vars)), &tgapi.Keyboard{InlineKeyboard: append(rows, v.back)}
}

// switchScreen is "w": the account's subscriptions to show another one of.
func (b *Bot) switchScreen(ctx context.Context, v *subView) (string, *tgapi.Keyboard) {
	rows := [][]tgapi.Button{}
	for _, s := range v.list {
		mark := ""
		if s.ID == v.u.ID {
			mark = "✓ "
		}
		rows = append(rows, []tgapi.Button{{Text: mark + s.Name, CallbackData: "u:" + strconv.FormatInt(s.ID, 10)}})
	}
	if len(v.list) < model.MaxLinks && b.canBuyNew(ctx) {
		rows = append(rows, []tgapi.Button{{Text: v.w.BuyAnother, CallbackData: "b"}})
	}
	return v.w.SwitchTitle, &tgapi.Keyboard{InlineKeyboard: append(rows, v.back)}
}

// supportButton leads to the admin's support, when there is one.
func (b *Bot) supportButton(ctx context.Context, cfg bottext.Config, w *bottext.WordTable) (tgapi.Button, bool) {
	sup := b.supportURL(ctx)
	if sup == "" {
		return tgapi.Button{}, false
	}
	return tgapi.Button{Text: cfg.LabelOf("support", w.Support), IconCustomEmojiID: cfg.IconOf("support"), URL: sup}, true
}

func (b *Bot) welcome(ctx context.Context, cfg bottext.Config, w *bottext.WordTable, chat int64, notice string) (string, *tgapi.Keyboard) {
	brand := b.brand(ctx)
	text := bottext.Render(cfg.AllTexts().Welcome, map[string]string{"brand": brand})
	if notice != "" {
		text = html.EscapeString(notice) + "\n\n" + text
	}
	rows := b.trialRow(ctx, w, chat)
	if btn, ok := b.freeButton(ctx, cfg, chat); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	if b.canBuyNew(ctx) {
		rows = append(rows, []tgapi.Button{{Text: w.Buy, CallbackData: "b"}})
	}
	if btn, ok := b.balanceButton(ctx, w, chat); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	if btn, ok := b.supportButton(ctx, cfg, w); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	if rows == nil {
		return text, nil
	}
	return text, &tgapi.Keyboard{InlineKeyboard: rows}
}

// trialRow is the button of the trial, nothing when the account may not have it.
func (b *Bot) trialRow(ctx context.Context, w *bottext.WordTable, chat int64) [][]tgapi.Button {
	shop := b.d.Backend.Shop()
	if o, _, ok := shop.TrialOffer(ctx, chat); ok {
		return [][]tgapi.Button{{{Text: fmt.Sprintf(w.TrialPaid, cheapest(w, model.Offer{Stars: o.Stars, Rub: o.Rub})), CallbackData: "tr"}}}
	}
	if shop.TrialOpen(ctx, chat) {
		return [][]tgapi.Button{{{Text: w.Trial, CallbackData: "tr"}}}
	}
	return nil
}

// menu is the admin's main menu as buttons.
func (b *Bot) menu(ctx context.Context, cfg bottext.Config, w *bottext.WordTable, chat int64, subs int) *tgapi.Keyboard {
	var rows [][]tgapi.Button
	for _, mb := range cfg.Buttons {
		if !mb.On {
			continue
		}
		btn, ok := b.menuButton(ctx, cfg, mb)
		if !ok {
			continue
		}
		btn.IconCustomEmojiID = mb.Icon
		if mb.Row && len(rows) > 0 && len(rows[len(rows)-1]) < 3 {
			rows[len(rows)-1] = append(rows[len(rows)-1], btn)
		} else {
			rows = append(rows, []tgapi.Button{btn})
		}
	}
	// An account the admin tests the trial with takes it again beside the subscriptions it has.
	rows = append(rows, b.trialRow(ctx, w, chat)...)
	// The free plan comes back to the menu once the account's free subscription has ended.
	if btn, ok := b.freeButton(ctx, cfg, chat); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	// The promo codes entry is the admin's to hide, and it opens the Mini App page's promo
	// block: it is there only while the Mini App takes the account's codes (promoCodes).
	if url := b.miniAppURL(ctx, cfg); url != "" && cfg.PromoButton && b.promoCodes(ctx, chat) {
		rows = append(rows, []tgapi.Button{{Text: w.Promo, WebApp: &tgapi.WebApp{URL: url + "#promocodes"}}})
	}
	if btn, ok := b.balanceButton(ctx, w, chat); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	// The list of subscriptions is where another one is bought too: it shows with one
	// subscription as soon as a second may be bought.
	if subs > 1 || subs == 1 && subs < model.MaxLinks && b.canBuyNew(ctx) {
		rows = append(rows, []tgapi.Button{{Text: fmt.Sprintf("%s (%d)", w.Subscriptions, subs), CallbackData: "w"}})
	}
	return &tgapi.Keyboard{InlineKeyboard: rows}
}

// menuButton is a button of the admin's as Telegram takes it; ok is false for one that leads
// nowhere now.
func (b *Bot) menuButton(ctx context.Context, cfg bottext.Config, mb bottext.MenuButton) (btn tgapi.Button, ok bool) {
	btn.Text = mb.Label
	switch mb.Action {
	case "sub":
		btn.CallbackData = "s"
	case "devices":
		btn.CallbackData = "d"
	case "connect":
		btn.CallbackData = "c"
	case "renew":
		btn.CallbackData = "r"
	case "support":
		btn.URL = b.supportURL(ctx)
		return btn, btn.URL != ""
	case "app":
		return b.pageButton(ctx, cfg, mb.Label)
	case "url":
		btn.URL = mb.URL
	case "page":
		btn.CallbackData = "p:" + mb.ID
	default:
		return tgapi.Button{}, false
	}
	return btn, true
}

// pageButton opens the subscription page: in the Mini App when Telegram can load it,
// else in the browser.
func (b *Bot) pageButton(ctx context.Context, cfg bottext.Config, label string) (tgapi.Button, bool) {
	if url := b.miniAppURL(ctx, cfg); url != "" {
		return tgapi.Button{Text: label, WebApp: &tgapi.WebApp{URL: url}}, true
	}
	return tgapi.Button{}, false
}

func (b *Bot) devices(ctx context.Context, w *bottext.WordTable, u model.User, cmd string, id int64, notice string, now time.Time) (string, *tgapi.Keyboard) {
	back := []tgapi.Button{{Text: w.Back, CallbackData: "m"}}
	binding := b.d.Backend.DeviceBinding(ctx)
	head := "<b>" + w.DevicesTitle + "</b> · " + html.EscapeString(b.vars(ctx, w, u, now)["devices"])
	if !binding {
		limit := "∞"
		if u.DeviceLimit.Valid {
			limit = strconv.FormatInt(u.DeviceLimit.Int64, 10)
		}
		return head + "\n\n" + html.EscapeString(fmt.Sprintf(w.DevicesOff, limit)), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{back}}
	}
	devs, err := b.d.Backend.Devices(ctx, u.ID)
	if err != nil {
		devs = nil
	}
	used, err := b.d.Backend.DeviceTraffic(ctx, u.ID)
	if err != nil {
		used = map[int64]int64{}
	}
	rules, err := b.d.Backend.UnbindState(ctx, u.ID)
	if err != nil {
		b.d.Log.Warn("telegram: unbind rules", "err", err)
	}
	// No unbind buttons while none is left, or when only the admin unbinds.
	waiting := !rules.Next.IsZero() || rules.Rules.Off
	if cmd == "dc" && !waiting {
		if i := slices.IndexFunc(devs, func(d model.BoundDevice) bool { return d.ID == id }); i >= 0 {
			return confirmUnbind(w, devs[i], rules.Rules.ReturnHours)
		}
	}
	lines := []string{head, ""}
	switch {
	case notice != "":
		lines = append([]string{html.EscapeString(notice), ""}, lines...)
	case !rules.Next.IsZero() && len(devs) > 0:
		// No buttons to tap while the limit is reached: the line says when they come back.
		lines = append([]string{"<b>" + html.EscapeString(fmt.Sprintf(w.Wait, w.When(rules.Next))) + "</b>", ""}, lines...)
	}
	rows := [][]tgapi.Button{}
	if len(devs) == 0 {
		lines = append(lines, html.EscapeString(w.DevicesNone))
	}
	for i, d := range devs {
		name := deviceName(w, d)
		lines = append(lines, fmt.Sprintf("%d. %s — %s", i+1, html.EscapeString(name), html.EscapeString(deviceDetails(w, d, used[d.ID], now))))
		if !waiting {
			rows = append(rows, []tgapi.Button{{Text: "❌ " + name, CallbackData: "dc:" + strconv.FormatInt(d.ID, 10)}})
		}
	}
	if len(devs) > 0 {
		lines = append(lines, "", html.EscapeString(devicesNote(w, u, rules, waiting)))
	}
	return strings.Join(lines, "\n"), &tgapi.Keyboard{InlineKeyboard: append(rows, back)}
}

// confirmUnbind asks whether to unbind a device, and says when it may come back: after
// returnHours, for one the panel knows again.
func confirmUnbind(w *bottext.WordTable, d model.BoundDevice, returnHours int) (string, *tgapi.Keyboard) {
	text := html.EscapeString(fmt.Sprintf(w.ConfirmUnbind, deviceName(w, d)))
	switch {
	case d.Hwid == "":
	case returnHours == model.ReturnNever:
		text += "\n\n" + html.EscapeString(w.ConfirmNever)
	case returnHours > 0:
		text += "\n\n" + html.EscapeString(fmt.Sprintf(w.ConfirmReturn, w.Span(returnHours)))
	}
	return text, &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{
		{{Text: w.YesUnbind, CallbackData: "du:" + strconv.FormatInt(d.ID, 10)}, {Text: w.Cancel, CallbackData: "d"}}}}
}

// deviceDetails is what the list says of a device after its name: its model and system, the app,
// the traffic used and when it was seen.
func deviceDetails(w *bottext.WordTable, d model.BoundDevice, used int64, now time.Time) string {
	var details []string
	if d.Name != "" && d.Model != "" {
		details = append(details, d.Model)
	}
	if d.Hwid != "" && d.Model != "" && d.Os != "" {
		details = append(details, strings.TrimSpace(d.Os+" "+d.OsVersion))
	}
	if app, _, _ := strings.Cut(strings.TrimSpace(d.App), " "); app != "" {
		details = append(details, strings.Replace(app, "/", " ", 1))
	}
	if used > 0 {
		details = append(details, w.Bytes(used))
	}
	return strings.Join(append(details, w.Ago(model.Time(d.LastSeen), now)), " · ")
}

// devicesNote is what stands under the list: what an unbind does and what is left of them.
func devicesNote(w *bottext.WordTable, u model.User, state model.UnbindState, waiting bool) string {
	note := []string{w.DevicesNote}
	if left := state.Left(); left >= 0 && !waiting {
		note = append(note, fmt.Sprintf(w.UnbindLeft, left, state.Rules.Limit, w.Period(state.Rules.Days)))
	}
	if !model.BindsDevices(u.DeviceMode) {
		note = append(note, w.OnlineNote)
	}
	switch r := state.Rules.ReturnHours; {
	case state.Rules.Off:
		note = append(note, w.UnbindOff)
	case r == model.ReturnNever:
		note = append(note, w.ReturnNever)
	case r > 0:
		note = append(note, fmt.Sprintf(w.ReturnNote, w.Span(r)))
	}
	return strings.Join(note, " ")
}

// deviceName: the device's own name (the admin's or the subscriber's, escaped where it is
// shown), else what its app reported.
func deviceName(w *bottext.WordTable, d model.BoundDevice) string {
	switch {
	case d.Name != "":
		return d.Name
	case d.Hwid == "":
		return w.SharedPlace
	case d.Model != "":
		return d.Model
	case d.Os != "":
		return strings.TrimSpace(d.Os + " " + d.OsVersion)
	}
	return w.Device
}

// act does what a tap changes — unbinding a device, showing another subscription — and
// says which screen to draw after it, with a line on top. A tap's effect never waits in
// the outbox: only its screen does, and a later tap may replace that.
func (b *Bot) act(ctx context.Context, chat int64, data string) (screen, notice string) {
	cmd, arg, _ := strings.Cut(data, ":")
	id, _ := strconv.ParseInt(arg, 10, 64)
	switch cmd {
	case "bt", "ba", "bx":
		return b.balanceAct(ctx, chat, cmd, arg)
	case "du":
		w := bottext.Words(b.config(ctx).Lang)
		_, u, ok := b.subs(ctx, chat)
		if !ok {
			return "m", ""
		}
		devs, _ := b.d.Backend.Devices(ctx, u.ID)
		for _, d := range devs {
			if d.ID != id {
				continue
			}
			err := b.d.Backend.Unbind(ctx, u.ID, id)
			switch {
			case err == nil:
				b.d.Log.Info("telegram: the subscriber unbound a device", "user", u.ID, "device", id)
				return "d", fmt.Sprintf(w.Unbound, deviceName(w, d))
			case errors.Is(err, model.ErrUnbindCooldown):
				st, _ := b.d.Backend.UnbindState(ctx, u.ID)
				return "d", fmt.Sprintf(w.Wait, w.When(st.Next))
			case errors.Is(err, model.ErrNotFound):
				return "d", ""
			case errors.Is(err, model.ErrUnbindOff):
				return "d", w.UnbindOff
			default:
				b.d.Log.Warn("telegram: device not unbound", "user", u.ID, "device", id, "err", err)
				return "d", w.UnbindFailed
			}
		}
		return "d", ""
	case "rn":
		return b.reissueAct(ctx, chat, id)
	case "u", "xu":
		// "xu" is the buy button of a traffic notice: that subscription's packages, not the
		// one the menu shows now. Only a subscription of this account is switched to.
		list, _, _ := b.subs(ctx, chat)
		for _, s := range list {
			if s.ID == id {
				_ = b.d.Backend.SetCurrent(ctx, chat, id)
				if cmd == "xu" {
					return "x", ""
				}
			}
		}
		return "m", ""
	case "rd":
		// Only a subscription of this account, and only its link: the subscription itself
		// stays as it is. The next one in the list is shown after it.
		w := bottext.Words(b.config(ctx).Lang)
		list, _, _ := b.subs(ctx, chat)
		for _, s := range list {
			if s.ID != id {
				continue
			}
			if err := b.d.Backend.Unlink(ctx, id); err != nil {
				b.d.Log.Warn("telegram: remove a subscription", "user", id, "err", err)
				return "s", ""
			}
			b.d.Log.Info("telegram: a subscription removed from its account", "user", id)
			return "m", fmt.Sprintf(w.Removed, nameOf(s))
		}
		return "m", ""
	}
	return data, ""
}

// vars are the {variables} of the admin's texts for one subscription.
func (b *Bot) vars(ctx context.Context, w *bottext.WordTable, u model.User, now time.Time) map[string]string {
	return VarsOf(ctx, b.d.Backend, b.d.Log, w, u, now)
}

// VarsOf are the {variables} of the admin's texts for subscription u as be has it: the
// bot's screens and notices and the panel's own messages to subscribers fill them alike.
func VarsOf(ctx context.Context, be Backend, log *slog.Logger, w *bottext.WordTable, u model.User, now time.Time) map[string]string {
	v := w.Vars(subscriptionOf(ctx, be, log, u, now), now)
	v["brand"] = BrandOf(ctx, be)
	// The subscription link itself: an admin's own menu text can show it without the
	// "Connect" screen.
	v["link"] = be.SubURL(ctx, u)
	return v
}

// nameOf is the name of subscription u in a text. An addon may have given it, so no messenger makes a
// link of it.
func nameOf(u model.User) string { return tgtext.Unlinked(u.Name).Plain }

// subscriptionOf is subscription u as the texts tell of it.
func subscriptionOf(ctx context.Context, be Backend, log *slog.Logger, u model.User, now time.Time) bottext.Subscription {
	grants, err := be.GrantsLeft(ctx, u.ID, now)
	if err != nil {
		log.Warn("telegram: traffic packages", "err", err)
	}
	used := u.UsedUp + u.UsedDown
	s := bottext.Subscription{Name: nameOf(u), State: bottext.State(model.State(u, grants.Main, now)), Used: used,
		Left: model.TrafficLeft(u.TrafficLimit, used, grants.Main), Packages: grants.Main, OnlineLimit: !model.BindsDevices(u.DeviceMode)}
	if u.ExpiresAt.Valid {
		s.ExpiresAt = model.Time(u.ExpiresAt.Int64)
	}
	if u.TrafficLimit.Valid {
		s.Limit = &u.TrafficLimit.Int64
	}
	if t, ok := model.NextReset(u, now); ok {
		s.ResetsAt = t
	}
	s.Devices, _ = be.DeviceCount(ctx, u.ID)
	if u.DeviceLimit.Valid {
		s.DeviceLimit = &u.DeviceLimit.Int64
	}
	return s
}

func (b *Bot) brand(ctx context.Context) string { return BrandOf(ctx, b.d.Backend) }

// promoCodes: the Mini App takes the account's promo codes (Backend.PromoCodes). A panel that
// cannot tell (an older one, an error) leaves the button where it was: the Mini App refuses a
// code by itself where it takes none.
func (b *Bot) promoCodes(ctx context.Context, chat int64) bool {
	on, err := b.d.Backend.PromoCodes(ctx, chat)
	if err != nil {
		b.d.Log.Warn("telegram: whether the Mini App takes promo codes", "err", err)
		return true
	}
	return on
}

// BrandOf is the panel's name for the service as the bot says it.
func BrandOf(ctx context.Context, be Backend) string {
	if s := be.Brand(ctx); s != "" {
		return s
	}
	return "VPN"
}

func (b *Bot) supportURL(ctx context.Context) string { return SupportURLOf(ctx, b.d.Backend) }

// SupportURLOf is the panel's support link when Telegram can open it.
func SupportURLOf(ctx context.Context, be Backend) string {
	s := be.SupportURL(ctx)
	if tgapi.SafeURL(s) {
		return s
	}
	return ""
}

func (b *Bot) subURL(ctx context.Context, u model.User) string {
	return b.d.Backend.SubURL(ctx, u)
}

// poolLines: one line per traffic pool with a limit — "WL: 30 GB of 100 GB + packages 50 GB".
func (b *Bot) poolLines(ctx context.Context, w *bottext.WordTable, userID int64) []string {
	pools, err := b.d.Backend.Pools(ctx, userID, b.d.Now())
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range pools {
		line := p.Name + ": " + fmt.Sprintf(w.TrafficOf, w.Bytes(p.Used), w.WithPackages(p.Limit, p.Extra))
		if p.Exhausted {
			line += " — " + w.PoolOut
		}
		out = append(out, line)
	}
	return out
}
