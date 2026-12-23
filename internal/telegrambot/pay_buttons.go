package telegrambot

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
)

// The ways to pay the bot has words of its own for. Any other is a payment addon by its id.
const (
	methodStars     = "stars"
	methodBalance   = "balance"
	methodYooKassa  = "yookassa"
	methodCryptoBot = "cryptobot"
)

// knownMethods are the ways to pay with a short code, in the order of their buttons. The codes are
// those of the bot of 2.x.
var knownMethods = []struct{ method, code string }{
	{methodStars, "s"}, {methodBalance, "b"}, {methodYooKassa, "y"}, {methodCryptoBot, "c"},
}

const (
	// addonCode starts the code of a payment addon, its id follows.
	addonCode = "a-"
	// maxCallbackData is what Telegram takes in a button: it refuses the whole message for more.
	maxCallbackData = 64
	// maxMessage is what the bot puts in a message: Telegram takes 4096 characters of the text it
	// shows, and the markup counted here as well leaves room.
	maxMessage = 4000
)

// methodRank is the place of a method among the buttons: the known ones first.
func methodRank(method string) int {
	for i, k := range knownMethods {
		if k.method == method {
			return i
		}
	}
	return len(knownMethods)
}

// codeOf is the code of a way to pay in the data of a button.
func codeOf(method string) string {
	if i := methodRank(method); i < len(knownMethods) {
		return knownMethods[i].code
	}
	return addonCode + method
}

// methodOf is the way to pay a button's code names. Whether it works now is the panel's to say.
func methodOf(code string) (method string, ok bool) {
	for _, k := range knownMethods {
		if k.code == code {
			return k.method, true
		}
	}
	id, ok := strings.CutPrefix(code, addonCode)
	return id, ok && id != ""
}

// named ends the data of a button of the shop with subscription user it is for. With several of them
// another one may be the one shown by the time it is pressed: somebody would pay for that one. An
// account with a single one has nothing to take for it, and a new one (0) has no id yet.
func (t *Turn) named(user int64) string {
	if user == 0 || len(t.Account.Subscriptions) < 2 {
		return ""
	}
	return ":" + strconv.FormatInt(user, 10)
}

// chosen parts what is chosen by a button of the shop from the subscription it is for (named), nil
// when the account has that one no longer. A button that names none, of a message sent while there was
// a single one or by the bot of 2.x, is for the one shown; sure tells that it can be for no other, as
// it must be to pay.
func (t *Turn) chosen(arg string) (what string, s *api.AccountSubscription, sure bool) {
	what, user, named := strings.Cut(arg, ":")
	if named {
		return what, t.owned(user), true
	}
	return what, t.Current(), len(t.Account.Subscriptions) == 1
}

// payRows are the buttons of the ways to pay prices, one a row; data is what stands before the code
// of the way in a button ("py:3.90:"), of what stands behind it (named).
func payRows(w *bottext.WordTable, data, of string, prices []api.OfferPrice) [][]tgapi.Button {
	prices = slices.Clone(prices)
	slices.SortStableFunc(prices, func(a, b api.OfferPrice) int {
		return cmp.Or(methodRank(a.Method)-methodRank(b.Method), strings.Compare(a.Method, b.Method))
	})
	rows := make([][]tgapi.Button, 0, len(prices)+1)
	for _, p := range prices {
		btn := tgapi.Button{Text: payLabel(w, p), CallbackData: data + codeOf(p.Method) + of}
		if len(btn.CallbackData) <= maxCallbackData {
			rows = append(rows, []tgapi.Button{btn})
		}
	}
	return rows
}

func payLabel(w *bottext.WordTable, p api.OfferPrice) string {
	amount := w.Price(p.Amount.Minor, p.Amount.Currency)
	switch p.Method {
	case methodStars:
		return fmt.Sprintf(w.PayStars, amount)
	case methodBalance:
		return fmt.Sprintf(w.PayBalance, amount)
	case methodYooKassa:
		return fmt.Sprintf(w.PayCard, amount)
	case methodCryptoBot:
		return fmt.Sprintf(w.PayCrypto, amount)
	}
	return fmt.Sprintf(w.PayAddon, plain(p.Title), amount)
}

// purchase is what an invoice is opened for.
type purchase struct {
	offer api.Offer
	user  int64  // the subscription it is for, 0 for a new one
	title string // what the invoice names
	done  string // what comes once it is paid
	gone  string // what to say when it is no longer sold
	code  string // of the way to pay, as in the button
	back  string // the data of the screen before
}

// pay opens the invoice of p and shows the button to pay it, or says why there is none. The screen has
// none of the admin's words: refused for them, it would be drawn again and open a second invoice.
func (b *Bot) pay(ctx context.Context, t *Turn, p purchase) Screen {
	method, ok := methodOf(p.code)
	if !ok {
		return t.said(t.W.PayUnavailable, p.back)
	}
	inv, err := b.invoice(ctx, t.Acc, InvoiceRequest{Kind: p.offer.Kind, Offer: p.offer.ID, User: p.user, Method: method})
	if method == methodBalance && unknownEnd(err) {
		b.d.Log.Warn("nobody tells whether the balance has paid", "kind", p.offer.Kind, "err", err)
		return t.said(t.W.PayUnknown, cmdMenu)
	}
	if err != nil {
		why := t.payRefusal(err)
		switch why {
		case t.W.NotForSale:
			why = p.gone
		case t.W.TrialUsed, t.W.TrialOff:
			if p.offer.Kind == offerTrial {
				p.back = cmdMenu // its screen would say no more
			}
		case t.W.PayUnavailable:
			b.d.Log.Warn("an invoice is not opened", "kind", p.offer.Kind, "method", method, "err", err)
		}
		return t.said(why, p.back)
	}
	price := t.W.Price(inv.Amount.Minor, inv.Amount.Currency)
	switch {
	case inv.Status == invoicePaid: // the notice of what was bought follows
		return t.said(fmt.Sprintf(t.W.BalancePaid, price), cmdMenu)
	case inv.PayURL == "":
		b.d.Log.Warn("an invoice has no address to pay at", "kind", p.offer.Kind, "method", method, "status", inv.Status)
		return t.said(t.W.PayUnavailable, p.back)
	}
	return Screen{HTML: fmt.Sprintf(t.W.Invoice, safe(p.title), safe(price), p.done),
		Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: fmt.Sprintf(t.W.PayButton, price), URL: inv.PayURL}}, t.backRow(p.back)}}}
}

// invoicePaid is the status of an invoice the balance paid at once.
const invoicePaid = "paid"

// payRefusal is what the buyer is told for a refusal of a purchase. A reason without words of its
// own, a new one too, is "unavailable", and so is a payment provider that did not answer.
func (t *Turn) payRefusal(err error) string {
	switch refusedFor(err) {
	case "not_for_sale", "new_off":
		return t.W.NotForSale
	case "too_many_invoices":
		return t.W.TooManyInvoices
	case "too_many_subs", "link_limit":
		return fmt.Sprintf(t.W.LinkLimit, t.Service.SubscriptionsMax)
	case refusedNotYours:
		return t.W.NoSub
	case "balance_low":
		return t.W.BalanceLow
	case "balance_off":
		return t.W.BalanceOff
	case "trial_used":
		return t.W.TrialUsed
	case "trial_off":
		return t.W.TrialOff
	}
	return t.W.PayUnavailable
}

// said is a screen of one sentence, words of the bot's own, with the way back to the screen of data.
func (t *Turn) said(words, data string) Screen {
	return Screen{HTML: safe(words), Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{t.backRow(data)}}}
}

func (t *Turn) backRow(data string) []tgapi.Button {
	return []tgapi.Button{{Text: t.W.Back, CallbackData: data}}
}

// fits tells whether a message holds html. Telegram counts a character outside the basic plane, an
// emoji, as two.
func fits(html string) bool { return len(utf16.Encode([]rune(html))) <= maxMessage }
