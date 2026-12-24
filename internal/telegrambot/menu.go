package telegrambot

import (
	"context"
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

// menuRow is how many buttons a row of the menu takes.
const menuRow = 3

func menuScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// Home is the main menu, the welcome for an account without a subscription: the screen anything
// that is gone leads to.
func (b *Bot) Home(ctx context.Context, t *Turn) (Screen, error) {
	if err := b.Expand(ctx, t, expandHome); err != nil {
		return Screen{}, err
	}
	s := t.Current()
	if s == nil {
		return b.welcomeScreen(ctx, t), nil
	}
	// An account the admin tests the trial with takes it again beside the subscriptions it has.
	rows := append(t.menuRows(), t.trialRow(t.trialAgain())...)
	// The free plan comes back to the menu once the account's free subscription has ended.
	if b.offered(ctx, t, offerFree) != nil {
		rows = append(rows, t.freeRow())
	}
	if t.Cfg.MiniApp && t.Cfg.PromoButton && b.promoCodes(ctx, t) {
		rows = append(rows, []tgapi.Button{{Text: t.W.Promo, WebApp: &tgapi.WebApp{URL: promoCodesURL}}})
	}
	rows = append(rows, t.balanceRow()...)
	// The list of subscriptions is where another one is bought too: it shows with one subscription
	// as soon as a second may be bought.
	if n := len(t.Account.Subscriptions); n > 1 || t.CanBuyNew() {
		rows = append(rows, []tgapi.Button{{Text: fmt.Sprintf("%s (%d)", t.W.Subscriptions, n), CallbackData: "w"}})
	}
	return Screen{HTML: t.WithNotice(t.Text(TextMain, s.User, t.Vars(s))), Keyboard: &tgapi.Keyboard{InlineKeyboard: rows}}, nil
}

// menuRows are the admin's buttons.
func (t *Turn) menuRows() [][]tgapi.Button {
	rows := [][]tgapi.Button{}
	for _, mb := range t.Cfg.Menu {
		if !mb.On {
			continue
		}
		btn, ok := t.menuButton(mb)
		if !ok {
			continue
		}
		if last := len(rows) - 1; mb.Row && last >= 0 && len(rows[last]) < menuRow {
			rows[last] = append(rows[last], btn)
		} else {
			rows = append(rows, []tgapi.Button{btn})
		}
	}
	return rows
}

// menuButton is a button of the admin's as Telegram takes it; ok is false for one that leads
// nowhere now.
func (t *Turn) menuButton(mb MenuButton) (btn tgapi.Button, ok bool) {
	btn = tgapi.Button{Text: plain(mb.Text), IconCustomEmojiID: mb.Icon}
	switch mb.Action {
	case "sub":
		btn.CallbackData = "s"
	case "devices":
		btn.CallbackData = "d"
	case "connect":
		btn.CallbackData = "c"
	case "renew":
		btn.CallbackData = "r"
	case "page":
		btn.CallbackData = "p:" + mb.ID
	case "support":
		btn.URL = t.supportURL()
		return btn, btn.URL != ""
	case "app":
		btn.WebApp = &tgapi.WebApp{URL: miniAppURL}
		return btn, t.Cfg.MiniApp
	case "url":
		if t.bare {
			return btn, false
		}
		t.uses(wordsButton+"."+mb.ID, mb.URL)
		btn.URL = mb.URL
	default:
		return btn, false
	}
	return btn, true
}

// SupportButton leads to the admin's support, labeled as in the menu; ok is false without one.
func (t *Turn) SupportButton() (btn tgapi.Button, ok bool) {
	btn = tgapi.Button{Text: t.W.Support, URL: t.supportURL()}
	if mb, there := t.Cfg.button("support"); there {
		btn.Text, btn.IconCustomEmojiID = plain(mb.Text), mb.Icon
	}
	return btn, btn.URL != ""
}

func (t *Turn) supportURL() string {
	if t.Service.SupportURL == nil {
		return ""
	}
	return *t.Service.SupportURL
}

// trialAgain is the trial among the account's offers, where the panel puts that of a test account alone;
// nil: there is none.
func (t *Turn) trialAgain() *api.Offer {
	i := slices.IndexFunc(t.Account.Offers, func(o api.Offer) bool { return o.Kind == offerTrial })
	if i < 0 {
		return nil
	}
	return &t.Account.Offers[i]
}

// CanBuyNew: a new subscription is sold, and the account has room for it.
func (t *Turn) CanBuyNew() bool {
	return slices.ContainsFunc(t.Account.Offers, func(o api.Offer) bool { return o.Kind == offerNew })
}

// balanceRow is the entry of the balance with what is on it, nothing while it is off.
func (t *Turn) balanceRow() [][]tgapi.Button {
	balance := t.Account.Balance
	if balance == nil || !balance.Enabled || balance.Amount == nil {
		return nil
	}
	label := fmt.Sprintf(t.W.BalanceButton, t.W.Price(balance.Amount.Minor, balance.Amount.Currency))
	return [][]tgapi.Button{{{Text: label, CallbackData: "bl"}}}
}

func (t *Turn) freeRow() []tgapi.Button {
	return []tgapi.Button{{Text: plain(t.Cfg.Texts.FreeButton), CallbackData: "fp"}}
}

// promoCodes: the Mini App takes the account's promo codes. Where the panel does not say, the
// button stays: the Mini App refuses a code by itself.
func (b *Bot) promoCodes(ctx context.Context, t *Turn) bool {
	on, err := b.d.API.Promocodes(ctx, t.Acc)
	if err != nil {
		b.d.Log.Warn("whether the Mini App takes promo codes", "err", err)
		return true
	}
	return on
}
