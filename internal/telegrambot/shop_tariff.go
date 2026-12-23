package telegrambot

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

// counter is where a tariff is sold: the kind of its offers and the commands of its screens.
type counter struct{ kind, list, tariff, pay string }

var (
	buying   = counter{kind: offerNew, list: "b", tariff: "tn", pay: "pn"}
	renewing = counter{kind: offerRenew, list: "r", tariff: "t", pay: "py"}
)

// buyTariffScreen is "tn:<tariff>": its terms or the ways to pay for a new subscription.
func buyTariffScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	if !t.CanBuyNew() {
		return b.noNew(ctx, t)
	}
	return t.tariffScreen(buying, arg, 0), nil
}

// renewTariffScreen is "t:<tariff>": its terms or the ways to pay for a renewal.
func renewTariffScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	tariff, s, _ := t.chosen(arg)
	if s == nil {
		return b.Home(ctx, t)
	}
	return t.tariffScreen(renewing, tariff, s.User), nil
}

// tariffRef is a tariff as the data of a button names it, "<id>" or "<id>.<days>". Without days it
// is the first term, as on the buttons sent before a tariff could have several.
type tariffRef struct {
	id   int64
	days *int64
}

func parseTariffRef(s string) tariffRef {
	id, days, several := strings.Cut(s, ".")
	var ref tariffRef
	ref.id, _ = strconv.ParseInt(id, 10, 64) // 0 is no tariff
	if several {
		if n, err := strconv.ParseInt(days, 10, 64); err == nil && n >= 0 {
			ref.days = &n
		}
	}
	return ref
}

func (r tariffRef) String() string {
	s := strconv.FormatInt(r.id, 10)
	if r.days != nil {
		s += "." + strconv.FormatInt(*r.days, 10)
	}
	return s
}

// term is the offer r names, among the terms of its tariff.
func (r tariffRef) term(terms []api.Offer) (api.Offer, bool) {
	i := slices.IndexFunc(terms, func(o api.Offer) bool {
		if r.days == nil {
			return isFirstTerm(o)
		}
		return daysOf(o) == *r.days
	})
	if i < 0 {
		return api.Offer{}, false
	}
	return terms[i], true
}

func isFirstTerm(o api.Offer) bool { return o.FirstTerm != nil && *o.FirstTerm }

// tariffScreen is one tariff with a button a way to pay, or a button a term when it has several: for
// subscription user, 0 for a new one.
func (t *Turn) tariffScreen(c counter, tariff string, user int64) Screen {
	ref := parseTariffRef(tariff)
	back := c.list
	if ref.days != nil {
		back = c.tariff + ":" + strconv.FormatInt(ref.id, 10) + t.named(user)
	}
	terms := t.termsOf(c.kind, ref.id, user)
	switch {
	case len(terms) == 0:
		return t.said(t.W.NotForSale, back)
	case ref.days == nil && len(terms) > 1:
		return t.termsScreen(c, terms, user, back)
	case ref.days == nil && !isFirstTerm(terms[0]):
		// Nobody takes the price of the first term now. The buttons name the one that is sold: an
		// invoice without days is for the first.
		days := daysOf(terms[0])
		ref.days = &days
	}
	o, ok := ref.term(terms)
	if !ok {
		return t.said(t.W.NotForSale, back)
	}
	ask := t.W.PayHow
	if o.ChangesTariff != nil && *o.ChangesTariff {
		ask += "\n<i>" + safe(t.W.CarryOver) + "</i>"
	}
	rows := payRows(t.W, c.pay+":"+ref.String()+":", t.named(user), o.Prices)
	return Screen{HTML: t.tariffText(o, o.Summary, ask), Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, t.backRow(back))}}
}

// termsOf are the terms of tariff id on sale as kind, for subscription user or a new one.
func (t *Turn) termsOf(kind string, id, user int64) []api.Offer {
	for _, o := range t.tariffs(kind, user) {
		if o.id == id {
			return o.terms
		}
	}
	return nil
}

// termsScreen is a tariff sold for several terms, a button each.
func (t *Turn) termsScreen(c counter, terms []api.Offer, user int64, back string) Screen {
	rows := make([][]tgapi.Button, 0, len(terms)+1)
	for _, o := range terms {
		days := daysOf(o)
		term, _ := splitSummary(o)
		data := c.tariff + ":" + tariffRef{id: *o.TariffID, days: &days}.String() + t.named(user)
		rows = append(rows, []tgapi.Button{{Text: t.priced(term, []api.Offer{o}), CallbackData: data}})
	}
	_, limits := splitSummary(terms[0])
	return Screen{HTML: t.tariffText(terms[0], limits, t.W.PickTerm), Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, t.backRow(back))}}
}

// tariffText is a tariff on its own screen: its name, its limits, what it is made of, the admin's
// description and the question under it, HTML of the bot's own.
func (t *Turn) tariffText(o api.Offer, limits, ask string) string {
	text := func(note string) string {
		return "<b>" + safe(o.Title) + "</b>\n" + safe(limits) + contentsOf(o) + note + "\n\n" + ask
	}
	return t.briefly(func() string { return text(t.noteOf(o)) }, func() string { return text("") })
}
