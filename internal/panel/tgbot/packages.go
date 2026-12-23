package tgbot

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/tgapi"
)

// Traffic packages (GitHub issue #12) in the subscription screen. Callback data: x the
// packages for the shown subscription, xk:<package> one of them, xp:<package>:<p> pay
// for it (<p> as in the shop).

// packageOffers lists the packages the subscription can buy; nil without payments.
func (b *Bot) packageOffers(ctx context.Context, userID int64) []model.PackageOffer {
	shop := b.d.Backend.Shop()
	o, _, err := shop.PackageOffers(ctx, userID)
	if err != nil {
		b.d.Log.Warn("telegram: package offers", "err", err)
		return nil
	}
	return o
}

// trafficShop draws the screens of buying traffic for subscription u.
func (b *Bot) trafficShop(ctx context.Context, w *bottext.WordTable, chat int64, u model.User, cmd, arg, notice string) (string, *tgapi.Keyboard) {
	switch cmd {
	case "xk":
		id, _ := strconv.ParseInt(arg, 10, 64)
		return b.trafficPackage(ctx, w, u.ID, id)
	case "xp":
		id, _, _ := strings.Cut(arg, ":")
		return b.trafficInvoice(ctx, w, chat, u.ID, arg, []tgapi.Button{{Text: w.Back, CallbackData: "xk:" + id}})
	}
	lines := []string{"<b>" + html.EscapeString(fmt.Sprintf(w.TrafficTitle, nameOf(u))) + "</b>", ""}
	if notice != "" {
		lines = append([]string{html.EscapeString(notice), ""}, lines...)
	}
	lang := b.lang(ctx)
	rows := [][]tgapi.Button{}
	offers := b.packageOffers(ctx, u.ID)
	for _, o := range offers {
		lines = append(lines, "• <b>"+html.EscapeString(o.Package.Name)+"</b> — "+html.EscapeString(model.DescribePackage(o.Package, o.Pool, lang)))
		price := cheapest(w, model.Offer{Stars: o.Stars, Rub: o.Rub})
		rows = append(rows, []tgapi.Button{{Text: o.Package.Name + " · " + price, CallbackData: "xk:" + strconv.FormatInt(o.Package.ID, 10)}})
	}
	if len(offers) == 0 {
		lines = append(lines, html.EscapeString(w.PayUnavailable))
	}
	return strings.Join(lines, "\n"), &tgapi.Keyboard{InlineKeyboard: append(rows, []tgapi.Button{{Text: w.Back, CallbackData: "s"}})}
}

// trafficPackage: one package and a button per way to pay.
func (b *Bot) trafficPackage(ctx context.Context, w *bottext.WordTable, userID, id int64) (string, *tgapi.Keyboard) {
	back := []tgapi.Button{{Text: w.Back, CallbackData: "x"}}
	shop := b.d.Backend.Shop()
	offers, av, err := shop.PackageOffers(ctx, userID)
	if err != nil {
		return html.EscapeString(w.PayUnavailable), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{back}}
	}
	for _, o := range offers {
		if o.Package.ID != id {
			continue
		}
		text := "<b>" + html.EscapeString(o.Package.Name) + "</b>\n" + html.EscapeString(model.DescribePackage(o.Package, o.Pool, b.lang(ctx))) + "\n\n" + w.PayHow
		return text, &tgapi.Keyboard{InlineKeyboard: append(payButtons(w, "xp:"+strconv.FormatInt(id, 10)+":", o.Stars, o.Rub, av, b.addonName(ctx)), back)}
	}
	return html.EscapeString(w.PackageGone), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{back}}
}

// payButtons: a button per provider that takes the price; data is the callback prefix
// the provider's code is added to, name names the marketplace's adapters.
func payButtons(w *bottext.WordTable, data string, stars, rub int64, av model.Available, name func(id string) string) [][]tgapi.Button {
	rows := [][]tgapi.Button{}
	if stars > 0 {
		rows = append(rows, []tgapi.Button{{Text: fmt.Sprintf(w.PayStars, w.Price(stars, "XTR")), CallbackData: data + "s"}})
	}
	if rub <= 0 {
		return rows
	}
	if av.Balance.On() {
		rows = append(rows, []tgapi.Button{{Text: fmt.Sprintf(w.PayBalance, w.Price(av.Balance.FromRub(rub), av.Balance.Currency)), CallbackData: data + "b"}})
	}
	// Cards first: YooKassa, then CryptoBot, then the rest by id. Those two keep the words
	// buyers knew them by; the others go by their own names.
	ids := slices.Clone(av.Addons)
	rank := map[string]int{"yookassa": 0, "cryptobot": 1}
	slices.SortStableFunc(ids, func(a, b string) int {
		ra, oka := rank[a]
		rb, okb := rank[b]
		switch {
		case oka && okb:
			return ra - rb
		case oka:
			return -1
		case okb:
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, id := range ids {
		text := fmt.Sprintf(w.PayAddon, name(id), w.Price(rub, "RUB"))
		switch id {
		case "yookassa":
			text = fmt.Sprintf(w.PayCard, w.Price(rub, "RUB"))
		case "cryptobot":
			text = fmt.Sprintf(w.PayCrypto, w.Price(rub, "RUB"))
		}
		rows = append(rows, []tgapi.Button{{Text: text, CallbackData: data + addonCode(id)}})
	}
	return rows
}

// trafficInvoice opens the invoice for a package; like shopInvoice it runs off the update
// loop.
func (b *Bot) trafficInvoice(ctx context.Context, w *bottext.WordTable, chat, userID int64, arg string, back []tgapi.Button) (string, *tgapi.Keyboard) {
	idStr, code, _ := strings.Cut(arg, ":")
	id, _ := strconv.ParseInt(idStr, 10, 64)
	provider, ok := providerOf(code)
	shop := b.d.Backend.Shop()
	if !ok {
		return html.EscapeString(w.PayUnavailable), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{back}}
	}
	p, err := shop.PackageInvoice(ctx, model.PackageRequest{TgID: chat, UserID: userID, PackageID: id, Provider: provider})
	if err != nil {
		msg := payError(w, err)
		if msg == w.NotForSale {
			msg = w.PackageGone
		}
		return html.EscapeString(msg), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{back}}
	}
	text := fmt.Sprintf(w.Invoice, html.EscapeString(p.TariffName), html.EscapeString(w.Price(p.Amount, p.Currency)), w.PayPackage)
	if p.Provider == model.Balance {
		return balancePaidScreen(w, p.Amount, p.Currency)
	}
	return text, &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: fmt.Sprintf(w.PayButton, w.Price(p.Amount, p.Currency)), URL: p.PayUrl}}, back}}
}
