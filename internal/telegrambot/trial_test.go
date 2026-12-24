package telegrambot

import (
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

func trialAt(prices ...api.OfferPrice) []api.Offer {
	return []api.Offer{{ID: "trial", Kind: offerTrial, Title: "Trial", Summary: "3 дн. · 5 ГБ · устройств: 1", Prices: prices}}
}

// An account the admin tests the trial with has its button beside the subscriptions it has.
func TestMenuHasTheTrialOfATester(t *testing.T) {
	s := newStage(t)
	s.panel.set(func() { s.panel.account.Offers = append(s.panel.account.Offers, trialAt()...) })
	s.menu()
	from := s.tg.Count()
	s.say("hello")
	sent := s.done(from, "sendMessage", 1)[0]
	s.settle()
	if got := buttons(t, sent); !strings.Contains(got, "> "+cmdTrial) {
		t.Errorf("the buttons are\n%s", got)
	}
}

func TestTrialAsBefore(t *testing.T) {
	free, paid := &api.ShopTrial{TariffID: 1}, &api.ShopTrial{TariffID: 1, Paid: true}
	stars := api.OfferPrice{Method: "stars", Title: "Telegram Stars", Amount: api.Money{Minor: 5, Currency: currencyStars}}
	price := func(method, title string, minor int64) api.OfferPrice {
		return api.OfferPrice{Method: method, Title: title, Amount: *rub(minor)}
	}
	priced := trialAt(price("platega", "Платега", 1050), price("cryptobot", "CryptoBot", 1050), price("yookassa", "ЮKassa", 1050), stars)
	card := Invoice{Status: "pending", Title: "Trial", Amount: *rub(1050), PayURL: "{{pay_url:yookassa}}"}
	for _, c := range []struct {
		step, data string
		trial      *api.ShopTrial
		offers     []api.Offer
		err        error // of the trial or the invoice
		invoice    Invoice
		call       string
	}{
		{"given", "tr", free, nil, nil, Invoice{}, "trial"},
		{"the panel fails", "tr", free, nil, errDown, Invoice{}, "trial"},
		{"given once", "tr", free, nil, refusedBy("trial_used"), Invoice{}, "trial"}, // by another tap too
		{"off", "tr", nil, nil, refusedBy("trial_off"), Invoice{}, "trial"},
		{"nobody takes the price", "tr", nil, nil, refusedBy("trial_paid"), Invoice{}, "trial"},
		{"the ways to pay", "tr", paid, priced, nil, Invoice{}, ""},
		{"sold once: the ways to pay", "tr", paid, nil, nil, Invoice{}, ""},
		{"an invoice by card", "tp:y", paid, priced, nil, card, "invoice trial trial yookassa"},
		{"a way to pay that never was", "tp:zz", paid, priced, nil, Invoice{}, ""},
		{"sold once: an invoice", "tp:s", paid, nil, nil, Invoice{}, ""},
		{"at a price, off: an invoice", "tp:s", nil, nil, nil, Invoice{}, ""},
		{"paid from the balance", "tp:b", paid, priced, nil, Invoice{Status: "paid", Amount: *rub(1000)}, "invoice trial trial balance"},
	} {
		t.Run(c.step, func(t *testing.T) {
			s, p := moneyStage(t)
			p.account.Subscriptions, p.account.Current = nil, nil
			menu := s.menu()
			p.set(func() {
				p.shop.Trial, p.offers[offerTrial] = c.trial, c.offers
				p.trialErr, p.invoiceErr, p.invoice = c.err, c.err, c.invoice
			})
			asked := len(p.made())
			text, keyboard := s.tapped(menu, c.data)
			asBefore(t, "trial", c.step, text, keyboard)
			for _, call := range []string{"trial", "invoice"} {
				if got := p.asked(asked, call); got != (c.call != "" && c.call[:5] == call[:5]) {
					t.Errorf("%s is asked: %v", call, got)
				}
			}
			if c.call != "" && !p.asked(asked, c.call) {
				t.Errorf("%s is not asked: %v", c.call, p.made()[asked:])
			}
		})
	}
}
