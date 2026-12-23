package account

import (
	"context"

	"mikan/internal/panel/billing"
	"mikan/internal/textutil"
)

// PayMethod is a way to pay that works now.
type PayMethod struct {
	Method string `json:"method" doc:"stars, balance или id платёжного аддона"`
	Title  string `json:"title" doc:"Название для подписчика на языке бота"`
}

// Money is an amount in whole smallest units of its currency.
type Money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp" doc:"Сколько знаков после запятой: у XTR 0, у остальных 2"`
}

// OfferPrice is what an offer costs by one way to pay.
type OfferPrice struct {
	PayMethod
	Amount Money `json:"amount"`
}

// The currencies of the ways to pay but the balance, which has its own.
const (
	currencyStars = "XTR"
	currencyRub   = "RUB"
)

// till is a way to pay with what it makes of the prices of the panel, which are in Stars and rubles.
type till struct {
	PayMethod
	currency string
	amount   func(stars, rub int64) int64 // 0: it does not take this
}

func inStars(stars, _ int64) int64 { return stars }
func inRub(_, rub int64) int64     { return rub }

// tills are the ways to pay of av: Stars, the payment addons and the balance. The names of the addons
// are read at once.
func (s *Service) tills(ctx context.Context, av billing.Available, lang string) []till {
	var out []till
	if av.Stars {
		out = append(out, till{PayMethod{billing.Stars, "Telegram Stars"}, currencyStars, inStars})
	}
	for _, a := range s.d.Billing.AddonCheckouts(ctx, av.Addons, lang) {
		out = append(out, till{PayMethod{a.ID, a.Name}, currencyRub, inRub})
	}
	if av.Balance.On() {
		out = append(out, till{PayMethod{billing.Balance, textutil.Lang(lang).Pick("С баланса", "From the balance")}, av.Balance.Currency,
			func(_, rub int64) int64 { return av.Balance.FromRub(rub) }})
	}
	return out
}

// pricesOf are the prices of something for so many Stars and kopecks by each of tills that takes one
// of them, 0 being no price; none when nothing takes it.
func pricesOf(tills []till, stars, rub int64) []OfferPrice {
	out := []OfferPrice{}
	for _, t := range tills {
		if n := t.amount(stars, rub); n > 0 {
			out = append(out, OfferPrice{t.PayMethod, MoneyOf(n, t.currency)})
		}
	}
	return out
}

// MoneyOf is an amount as the panel counts it: Stars whole and every other currency in hundredths.
func MoneyOf(minor int64, currency string) Money {
	if currency == currencyStars {
		return Money{Minor: minor, Currency: currency}
	}
	return Money{Minor: minor, Currency: currency, Exp: 2}
}
