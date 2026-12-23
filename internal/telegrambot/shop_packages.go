package telegrambot

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

const (
	offerPackage = "package"
	// packageOffer starts the id of the offer of a traffic package, "p_<package>". The buttons
	// carry the package alone.
	packageOffer = "p_"
)

// packagesScreen is "x": the traffic packages for the subscription shown.
func packagesScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	s := t.Current()
	offers, err := b.offersFor(ctx, t, offerPackage, s.User)
	if err != nil {
		b.d.Log.Warn("the traffic packages", "err", err)
	}
	var lines []string
	var rows [][]tgapi.Button
	for _, o := range offers {
		id, ok := strings.CutPrefix(o.ID, packageOffer)
		if !ok {
			continue
		}
		lines = append(lines, "• <b>"+safe(o.Title)+"</b> — "+safe(o.Summary))
		rows = append(rows, []tgapi.Button{{Text: t.priced(o.Title, []api.Offer{o}), CallbackData: "xk:" + id + t.named(s.User)}})
	}
	if len(lines) == 0 {
		lines = []string{safe(t.W.PayUnavailable)}
	}
	return Screen{HTML: t.trimmed(fmt.Sprintf(t.W.TrafficTitle, t.NameOf(s)), lines),
		Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, t.backRow("s"))}}, nil
}

// packageScreen is "xk:<package>": the ways to pay for it.
func packageScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	id, s, _ := t.chosen(arg)
	if s == nil {
		return b.Home(ctx, t)
	}
	o, why := b.packageOf(ctx, t, id, s.User)
	if o == nil {
		return t.said(why, "x"), nil
	}
	return Screen{HTML: "<b>" + safe(o.Title) + "</b>\n" + safe(o.Summary) + "\n\n" + t.W.PayHow,
		Keyboard: &tgapi.Keyboard{InlineKeyboard: append(payRows(t.W, "xp:"+id+":", t.named(s.User), o.Prices), t.backRow("x"))}}, nil
}

// packageInvoiceScreen is "xp:<package>:<method>": its invoice.
func packageInvoiceScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	id, way, _ := strings.Cut(arg, ":")
	code, s, sure := t.chosen(way)
	switch {
	case s == nil:
		return b.Home(ctx, t)
	case !sure:
		return packageScreen(ctx, b, t, id)
	}
	back := "xk:" + id + t.named(s.User)
	o, why := b.packageOf(ctx, t, id, s.User)
	if o == nil {
		return t.said(why, back), nil
	}
	return b.pay(ctx, t, purchase{offer: *o, user: s.User, title: o.Title, done: t.W.PayPackage, gone: t.W.PackageGone, code: code, back: back}), nil
}

// packageOf is the offer of package id for subscription user, nil with what to say instead.
func (b *Bot) packageOf(ctx context.Context, t *Turn, id string, user int64) (o *api.Offer, why string) {
	offers, err := b.offersFor(ctx, t, offerPackage, user)
	if err != nil {
		b.d.Log.Warn("the traffic packages", "err", err)
		return nil, t.W.PayUnavailable
	}
	i := slices.IndexFunc(offers, func(o api.Offer) bool { return o.ID == packageOffer+id })
	if i < 0 {
		return nil, t.W.PackageGone
	}
	return &offers[i], ""
}

// offersFor are the offers of kind for subscription user of the account.
func (b *Bot) offersFor(ctx context.Context, t *Turn, kind string, user int64) ([]api.Offer, error) {
	return b.d.API.Offers(ctx, t.Acc, api.ListAccountOffersQuery{Kind: kind, User: &user})
}
