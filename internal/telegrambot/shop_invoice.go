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
	return b.tariffInvoice(ctx, t, buying, arg, 0, t.W.PayNew), nil
}

// renewInvoiceScreen is "py:<tariff>:<method>": the invoice of a renewal.
func renewInvoiceScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	return b.tariffInvoice(ctx, t, renewing, arg, t.Current().User, t.W.PayRenew), nil
}

// tariffInvoice opens the invoice for a tariff: for subscription user, 0 for a new one.
func (b *Bot) tariffInvoice(ctx context.Context, t *Turn, c counter, arg string, user int64, done string) Screen {
	tariff, code, _ := strings.Cut(arg, ":")
	ref, back := parseTariffRef(tariff), c.tariff+":"+tariff
	o, ok := ref.term(t.termsOf(c.kind, ref.id))
	if !ok { // taken off sale since the button was drawn
		return t.said(t.W.NotForSale, back)
	}
	title := o.Title
	if ref.days != nil { // of several terms: the invoice says which one
		term, _ := splitSummary(o)
		title += " · " + term
	}
	return b.pay(ctx, t, purchase{offer: o, user: user, title: title, done: done, gone: t.W.NotForSale, code: code, back: back})
}
