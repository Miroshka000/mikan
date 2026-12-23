package telegrambot

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

// offerRenew is the kind of the offers to renew a subscription.
const offerRenew = "renew"

// buyScreen is "b": the tariffs for a new subscription.
func buyScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	if !t.CanBuyNew() {
		return b.noNew(ctx, t)
	}
	return t.tariffList(t.W.BuyTitle, "tn", t.tariffs(offerNew, 0), [][]tgapi.Button{t.backRow(cmdMenu)}), nil
}

// noNew is what a button of a new subscription leads to when none is sold to the account.
func (b *Bot) noNew(ctx context.Context, t *Turn) (Screen, error) {
	if most := t.Service.SubscriptionsMax; t.Shop.Selling && t.Shop.NewSubscriptions && most > 0 && len(t.Account.Subscriptions) >= most {
		return t.said(fmt.Sprintf(t.W.LinkLimit, most), cmdMenu), nil
	}
	return b.Home(ctx, t)
}

// renewScreen is "r": the tariffs to renew the subscription shown with, the admin's text while none
// is sold.
func renewScreen(_ context.Context, _ *Bot, t *Turn, _ string) (Screen, error) {
	s := t.Current()
	var below [][]tgapi.Button
	if btn, ok := t.SupportButton(); ok {
		below = append(below, []tgapi.Button{btn})
	}
	below = append(below, t.backRow(cmdMenu))
	sold := t.tariffs(offerRenew, s.User)
	if len(sold) == 0 {
		return Screen{HTML: t.WithNotice(t.Text(TextRenew, s.User, t.Vars(s))), Keyboard: &tgapi.Keyboard{InlineKeyboard: below}}, nil
	}
	return t.tariffList(fmt.Sprintf(t.W.RenewTitle, t.NameOf(s)), "t", sold, below), nil
}

// tariffOffer is a tariff on sale: its terms, an offer each, in the order of the panel. There is
// one at least.
type tariffOffer struct {
	id    int64
	user  int64 // the subscription they renew, 0 for a new one
	terms []api.Offer
}

// tariffs are the tariffs sold as kind: for a new subscription (user 0), or to renew subscription user.
func (t *Turn) tariffs(kind string, user int64) []tariffOffer {
	var out []tariffOffer
	for _, o := range t.Account.Offers {
		if o.Kind != kind || o.TariffID == nil {
			continue
		}
		if kind == offerRenew && (o.User == nil || *o.User != user) {
			continue
		}
		i := slices.IndexFunc(out, func(have tariffOffer) bool { return have.id == *o.TariffID })
		if i < 0 {
			i, out = len(out), append(out, tariffOffer{id: *o.TariffID, user: user})
		}
		out[i].terms = append(out[i].terms, o)
	}
	return out
}

// tariffList shows the tariffs sold, a button each to the screen of cmd. A list too long for one
// message drops what each tariff is made of (its own screen shows it), then the lines that do not
// fit: the buttons lead to every tariff still.
func (t *Turn) tariffList(title, cmd string, sold []tariffOffer, below [][]tgapi.Button) Screen {
	rows := make([][]tgapi.Button, 0, len(sold)+len(below))
	for _, o := range sold {
		rows = append(rows, []tgapi.Button{{Text: t.priced(o.terms[0].Title, o.terms), CallbackData: cmd + ":" + strconv.FormatInt(o.id, 10) + t.named(o.user)}})
	}
	list := func(more func(o api.Offer) string) []string {
		lines := make([]string, 0, len(sold))
		for _, o := range sold {
			lines = append(lines, "• <b>"+safe(o.terms[0].Title)+"</b> — "+safe(o.summary())+more(o.terms[0]))
		}
		return lines
	}
	html := t.briefly(
		func() string {
			return t.listed(title, list(func(o api.Offer) string { return contentsOf(o) + t.noteOf(o) }))
		},
		func() string { return t.trimmed(title, list(func(api.Offer) string { return "" })) })
	return Screen{HTML: html, Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, below...)}}
}

// listed is a list under a title and the turn's notice.
func (t *Turn) listed(title string, lines []string) string {
	return t.WithNotice("<b>" + safe(title) + "</b>\n\n" + strings.Join(lines, "\n"))
}

// trimmed is listed without the last lines that do not fit.
func (t *Turn) trimmed(title string, lines []string) string {
	html := t.listed(title, lines)
	for ; len(lines) > 0 && !fits(html); html = t.listed(title, lines) {
		lines = lines[:len(lines)-1]
	}
	return html
}

// briefly is whole, or short when a message does not hold it. The admin's descriptions are then not
// on the screen, and the panel's refusal of it is not theirs.
func (t *Turn) briefly(whole, short func() string) string {
	if html := whole(); fits(html) {
		return html
	}
	maps.DeleteFunc(t.used, func(name string, _ bool) bool { return strings.HasPrefix(name, WordsDescription+".") })
	return short()
}

// priced is the text of a button: what it sells and the lowest price of terms.
func (t *Turn) priced(title string, terms []api.Offer) string {
	return plain(title) + " · " + cheapest(t.W, terms)
}

// summary is the line of a tariff in the list: its term, or the shortest and the longest of them,
// and the limits.
func (o tariffOffer) summary() string {
	if len(o.terms) == 1 {
		return o.terms[0].Summary
	}
	// A term of 0 days has no end: the longest of all.
	longer := func(a, b api.Offer) int {
		switch x, y := daysOf(a), daysOf(b); {
		case x == y:
			return 0
		case x == 0, y != 0 && x > y:
			return 1
		}
		return -1
	}
	first, limits := splitSummary(slices.MinFunc(o.terms, longer))
	last, _ := splitSummary(slices.MaxFunc(o.terms, longer))
	return first + " – " + last + " · " + limits
}

func daysOf(o api.Offer) int64 {
	if o.TermDays == nil {
		return 0
	}
	return *o.TermDays
}

// splitSummary parts the summary of a tariff's offer, "30 days · 150 GB · 3 devices", into the term
// and the limits: the panel writes the term first.
func splitSummary(o api.Offer) (term, limits string) {
	term, limits, _ = strings.Cut(o.Summary, " · ")
	return term, limits
}

// contentsOf is what a tariff is made of besides its limits, a line each under that of the limits.
func contentsOf(o api.Offer) string {
	var html strings.Builder
	for _, line := range o.Contents {
		html.WriteString("\n   " + safe(line))
	}
	return html.String()
}

// noteOf is the admin's description of a tariff on lines of its own, "" without one.
func (t *Turn) noteOf(o api.Offer) string {
	if o.Description == nil {
		return ""
	}
	note := t.Words(WordsDescription+"."+strconv.FormatInt(*o.TariffID, 10), *o.Description)
	if note == "" {
		return ""
	}
	return "\n" + note
}
