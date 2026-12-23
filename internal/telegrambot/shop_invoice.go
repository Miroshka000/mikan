package telegrambot

import (
	"context"
	"strings"
)

// buyInvoiceScreen is "pn:<tariff>:<method>": the invoice of a new subscription.
func buyInvoiceScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	if !t.CanBuyNew() {
		return b.noNew(ctx, t)
	}
	tariff, code, _ := strings.Cut(arg, ":")
	return b.tariffInvoice(ctx, t, tariffOrder{at: buying, tariff: tariff, code: code, done: t.W.PayNew}), nil
}

// renewInvoiceScreen is "py:<tariff>:<method>": the invoice of a renewal.
func renewInvoiceScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	tariff, way, _ := strings.Cut(arg, ":")
	code, s, sure := t.chosen(way)
	switch {
	case s == nil:
		return b.Home(ctx, t)
	case !sure:
		return renewTariffScreen(ctx, b, t, tariff)
	}
	return b.tariffInvoice(ctx, t, tariffOrder{at: renewing, tariff: tariff, code: code, user: s.User, done: t.W.PayRenew}), nil
}

// tariffOrder is a tariff somebody pays for.
type tariffOrder struct {
	at     counter
	tariff string // as a button names it (tariffRef)
	code   string // of the way to pay
	user   int64  // the subscription it is for, 0 for a new one
	done   string // what comes once it is paid
}

// tariffInvoice opens the invoice for a tariff.
func (b *Bot) tariffInvoice(ctx context.Context, t *Turn, p tariffOrder) Screen {
	ref, back := parseTariffRef(p.tariff), p.at.tariff+":"+p.tariff+t.named(p.user)
	o, ok := ref.term(t.termsOf(p.at.kind, ref.id, p.user))
	if !ok { // taken off sale since the button was drawn
		return t.said(t.W.NotForSale, back)
	}
	title := o.Title
	if ref.days != nil { // of several terms: the invoice says which one
		term, _ := splitSummary(o)
		title += " · " + term
	}
	return b.pay(ctx, t, purchase{offer: o, user: p.user, title: title, done: p.done, gone: t.W.NotForSale, code: p.code, back: back})
}
