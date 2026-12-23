package tgbot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/tgapi"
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
	// The balance is the account's, with or without a subscription.
	switch cmd {
	case "bl", "bt", "ba", "bx":
		return b.balanceScreen(ctx, w, chat, cmd, notice)
	}
	// Buying a new subscription works with or without one.
	if b.canBuyNew(ctx) {
		home := []tgapi.Button{{Text: w.Back, CallbackData: "m"}}
		switch cmd {
		case "b":
			return b.shopList(ctx, w, w.BuyTitle, "tn", notice, home)
		case "tn":
			return b.shopTariff(ctx, w, arg, "tn", "pn", nil, shopBack(w, "tn", arg, "b"))
		case "pn":
			id, _, _ := strings.Cut(arg, ":")
			return b.shopInvoice(ctx, w, chat, 0, arg, []tgapi.Button{{Text: w.Back, CallbackData: "tn:" + id}})
		}
	}
	switch cmd {
	case "tr":
		return b.takeTrial(ctx, w, chat)
	case "tp":
		return b.trialInvoice(ctx, w, chat, arg)
	case "fp":
		return b.takeFree(ctx, cfg, w, chat)
	}
	if !ok {
		return b.welcome(ctx, cfg, w, chat, notice)
	}
	now := b.d.Now()
	vars := b.vars(ctx, w, u, now)
	back := []tgapi.Button{{Text: w.Back, CallbackData: "m"}}
	withNotice := func(s string) string {
		if notice != "" {
			return html.EscapeString(notice) + "\n\n" + s
		}
		return s
	}
	switch cmd {
	case "t":
		return b.shopTariff(ctx, w, arg, "t", "py", &u, shopBack(w, "t", arg, "r"))
	case "py":
		id, _, _ := strings.Cut(arg, ":")
		return b.shopInvoice(ctx, w, chat, u.ID, arg, []tgapi.Button{{Text: w.Back, CallbackData: "t:" + id}})
	case "s":
		lines := []string{"<b>" + html.EscapeString(fmt.Sprintf(w.SubTitle, u.Name)) + "</b>", html.EscapeString(vars["state"]), "",
			"📅 " + html.EscapeString(vars["term"]), "📦 " + html.EscapeString(vars["traffic"])}
		for _, p := range b.poolLines(ctx, w, u.ID) {
			lines = append(lines, "📦 "+html.EscapeString(p))
		}
		if r := vars["reset"]; r != "" {
			lines = append(lines, html.EscapeString(fmt.Sprintf(w.Resets, r)))
		}
		lines = append(lines, "📱 "+html.EscapeString(vars["devices"]))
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
		return withNotice(strings.Join(lines, "\n")), &tgapi.Keyboard{InlineKeyboard: append(rows, back)}
	case "rm":
		// The id goes with the button: a tap after switching subscriptions removes the
		// one that was asked about, not the one shown now.
		return withNotice(html.EscapeString(fmt.Sprintf(w.ConfirmRemove, u.Name))), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{
			{{Text: w.YesRemove, CallbackData: "rd:" + strconv.FormatInt(u.ID, 10)}, {Text: w.Cancel, CallbackData: "s"}}}}
	case "rl":
		text, kb, ok := b.reissueConfirm(ctx, w, u)
		if !ok {
			// Stale button: the subscription screen says why there is none now.
			return b.screen(ctx, cfg, chat, "s", text)
		}
		return withNotice(text), kb
	case "x", "xk", "xp":
		return b.trafficShop(ctx, w, chat, u, cmd, arg, notice)
	case "e", "ep":
		return b.extraDevice(ctx, w, chat, u, cmd, arg, notice)
	case "d", "dc":
		id, _ := strconv.ParseInt(arg, 10, 64)
		return b.devices(ctx, w, u, cmd, id, notice, now)
	case "c":
		text := "<b>" + w.ConnectTitle + "</b>\n\n" + fmt.Sprintf(w.ConnectText, html.EscapeString(b.subURL(ctx, u)))
		rows := [][]tgapi.Button{}
		if btn, ok := b.pageButton(ctx, cfg, w, w.OpenPage); ok {
			rows = append(rows, []tgapi.Button{btn})
		}
		return withNotice(text), &tgapi.Keyboard{InlineKeyboard: append(rows, back)}
	case "r":
		if offers, _ := b.offers(ctx); len(offers) > 0 {
			text, kb := b.shopList(ctx, w, fmt.Sprintf(w.RenewTitle, u.Name), "t", notice, nil)
			if sup := b.supportURL(ctx); sup != "" {
				kb.InlineKeyboard = append(kb.InlineKeyboard, []tgapi.Button{{Text: cfg.LabelOf("support", w.Support), IconCustomEmojiID: cfg.IconOf("support"), URL: sup}})
			}
			kb.InlineKeyboard = append(kb.InlineKeyboard, back)
			return text, kb
		}
		rows := [][]tgapi.Button{}
		if sup := b.supportURL(ctx); sup != "" {
			rows = append(rows, []tgapi.Button{{Text: cfg.LabelOf("support", w.Support), IconCustomEmojiID: cfg.IconOf("support"), URL: sup}})
		}
		return withNotice(bottext.Render(cfg.AllTexts().Renew, vars)), &tgapi.Keyboard{InlineKeyboard: append(rows, back)}
	case "p":
		for _, btn := range cfg.Buttons {
			if btn.Action == "page" && btn.ID == arg {
				return withNotice(bottext.Render(btn.Text, vars)), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{back}}
			}
		}
	case "w":
		rows := [][]tgapi.Button{}
		for _, s := range list {
			mark := ""
			if s.ID == u.ID {
				mark = "✓ "
			}
			rows = append(rows, []tgapi.Button{{Text: mark + s.Name, CallbackData: "u:" + strconv.FormatInt(s.ID, 10)}})
		}
		if len(list) < model.MaxLinks && b.canBuyNew(ctx) {
			rows = append(rows, []tgapi.Button{{Text: w.BuyAnother, CallbackData: "b"}})
		}
		return w.SwitchTitle, &tgapi.Keyboard{InlineKeyboard: append(rows, back)}
	}
	return withNotice(bottext.Render(cfg.AllTexts().Main, vars)), b.menu(ctx, cfg, w, chat, len(list))
}

func (b *Bot) welcome(ctx context.Context, cfg bottext.Config, w *bottext.WordTable, chat int64, notice string) (string, *tgapi.Keyboard) {
	brand := b.brand(ctx)
	text := bottext.Render(cfg.AllTexts().Welcome, map[string]string{"brand": brand})
	if notice != "" {
		text = html.EscapeString(notice) + "\n\n" + text
	}
	var rows [][]tgapi.Button
	shop := b.d.Backend.Shop()
	if o, _, ok := shop.TrialOffer(ctx, chat); ok {
		rows = append(rows, []tgapi.Button{{Text: fmt.Sprintf(w.TrialPaid, cheapest(w, model.Offer{Stars: o.Stars, Rub: o.Rub})), CallbackData: "tr"}})
	} else if shop.TrialOpen(ctx, chat) {
		rows = append(rows, []tgapi.Button{{Text: w.Trial, CallbackData: "tr"}})
	}
	if btn, ok := b.freeButton(ctx, cfg, w, chat); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	if b.canBuyNew(ctx) {
		rows = append(rows, []tgapi.Button{{Text: w.Buy, CallbackData: "b"}})
	}
	if btn, ok := b.balanceButton(ctx, w, chat); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	if sup := b.supportURL(ctx); sup != "" {
		rows = append(rows, []tgapi.Button{{Text: cfg.LabelOf("support", w.Support), IconCustomEmojiID: cfg.IconOf("support"), URL: sup}})
	}
	if rows == nil {
		return text, nil
	}
	return text, &tgapi.Keyboard{InlineKeyboard: rows}
}

// menu is the admin's main menu as buttons.
func (b *Bot) menu(ctx context.Context, cfg bottext.Config, w *bottext.WordTable, chat int64, subs int) *tgapi.Keyboard {
	var rows [][]tgapi.Button
	for _, mb := range cfg.Buttons {
		if !mb.On {
			continue
		}
		var btn tgapi.Button
		switch mb.Action {
		case "sub":
			btn = tgapi.Button{Text: mb.Label, CallbackData: "s"}
		case "devices":
			btn = tgapi.Button{Text: mb.Label, CallbackData: "d"}
		case "connect":
			btn = tgapi.Button{Text: mb.Label, CallbackData: "c"}
		case "renew":
			btn = tgapi.Button{Text: mb.Label, CallbackData: "r"}
		case "support":
			sup := b.supportURL(ctx)
			if sup == "" {
				continue
			}
			btn = tgapi.Button{Text: mb.Label, URL: sup}
		case "app":
			var ok bool
			if btn, ok = b.pageButton(ctx, cfg, w, mb.Label); !ok {
				continue
			}
		case "url":
			btn = tgapi.Button{Text: mb.Label, URL: mb.URL}
		case "page":
			btn = tgapi.Button{Text: mb.Label, CallbackData: "p:" + mb.ID}
		default:
			continue
		}
		btn.IconCustomEmojiID = mb.Icon
		if mb.Row && len(rows) > 0 && len(rows[len(rows)-1]) < 3 {
			rows[len(rows)-1] = append(rows[len(rows)-1], btn)
		} else {
			rows = append(rows, []tgapi.Button{btn})
		}
	}
	// The free plan comes back to the menu once the account's free subscription has ended.
	if btn, ok := b.freeButton(ctx, cfg, w, chat); ok {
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

// pageButton opens the subscription page: in the Mini App when Telegram can load it,
// else in the browser.
func (b *Bot) pageButton(ctx context.Context, cfg bottext.Config, w *bottext.WordTable, label string) (tgapi.Button, bool) {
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
	name := func(d model.BoundDevice) string { return deviceName(w, d) }
	rules, err := b.d.Backend.UnbindState(ctx, u.ID)
	if err != nil {
		b.d.Log.Warn("telegram: unbind rules", "err", err)
	}
	// No unbind buttons while none is left, or when only the admin unbinds.
	waiting := !rules.Next.IsZero() || rules.Rules.Off
	if cmd == "dc" && !waiting {
		for _, d := range devs {
			if d.ID == id {
				text := html.EscapeString(fmt.Sprintf(w.ConfirmUnbind, name(d)))
				switch r := rules.Rules.ReturnHours; {
				case d.Hwid == "":
				case r == model.ReturnNever:
					text += "\n\n" + html.EscapeString(w.ConfirmNever)
				case r > 0:
					text += "\n\n" + html.EscapeString(fmt.Sprintf(w.ConfirmReturn, w.Span(r)))
				}
				return text, &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{
					{{Text: w.YesUnbind, CallbackData: "du:" + strconv.FormatInt(id, 10)}, {Text: w.Cancel, CallbackData: "d"}}}}
			}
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
		meta := []string{}
		if d.Name != "" && d.Model != "" {
			meta = append(meta, d.Model)
		}
		if d.Hwid != "" && d.Model != "" && d.Os != "" {
			meta = append(meta, strings.TrimSpace(d.Os+" "+d.OsVersion))
		}
		if app, _, _ := strings.Cut(strings.TrimSpace(d.App), " "); app != "" {
			meta = append(meta, strings.Replace(app, "/", " ", 1))
		}
		if n := used[d.ID]; n > 0 {
			meta = append(meta, w.Bytes(n))
		}
		meta = append(meta, w.Ago(model.Time(d.LastSeen), now))
		lines = append(lines, fmt.Sprintf("%d. %s — %s", i+1, html.EscapeString(name(d)), html.EscapeString(strings.Join(meta, " · "))))
		if !waiting {
			rows = append(rows, []tgapi.Button{{Text: "❌ " + name(d), CallbackData: "dc:" + strconv.FormatInt(d.ID, 10)}})
		}
	}
	if len(devs) > 0 {
		note := []string{w.DevicesNote}
		if !model.BindsDevices(u.DeviceMode) {
			note = append(note, w.OnlineNote)
		}
		switch r := rules.Rules.ReturnHours; {
		case rules.Rules.Off:
			note = append(note, w.UnbindOff)
		case r == model.ReturnNever:
			note = append(note, w.ReturnNever)
		case r > 0:
			note = append(note, fmt.Sprintf(w.ReturnNote, w.Span(r)))
		}
		if left := rules.Left(); left >= 0 && !waiting {
			note = append(note[:1], append([]string{fmt.Sprintf(w.UnbindLeft, left, rules.Rules.Limit, w.Period(rules.Rules.Days))}, note[1:]...)...)
		}
		lines = append(lines, "", html.EscapeString(strings.Join(note, " ")))
	}
	return strings.Join(lines, "\n"), &tgapi.Keyboard{InlineKeyboard: append(rows, back)}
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
			return "m", fmt.Sprintf(w.Removed, s.Name)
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

// subscriptionOf is subscription u as the texts tell of it.
func subscriptionOf(ctx context.Context, be Backend, log *slog.Logger, u model.User, now time.Time) bottext.Subscription {
	grants, err := be.GrantsLeft(ctx, u.ID, now)
	if err != nil {
		log.Warn("telegram: traffic packages", "err", err)
	}
	used := u.UsedUp + u.UsedDown
	s := bottext.Subscription{Name: u.Name, State: bottext.State(model.State(u, grants.Main, now)), Used: used,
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

// supportURL is the panel's support link when Telegram can open it.
func (b *Bot) supportURL(ctx context.Context) string {
	s := b.d.Backend.SupportURL(ctx)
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
