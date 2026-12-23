package telegrambot

import (
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
)

const (
	currencyRub   = "RUB"
	currencyStars = "XTR"
)

// cheapest is the price a button shows for terms, the offers of one thing that differ in the term:
// the lowest in rubles when it is sold for them, else in Stars; "from" it with several terms. ""
// when none has a price.
func cheapest(w *bottext.WordTable, terms []api.Offer) string {
	price, ok := lowest(terms, currencyRub)
	if !ok {
		price, ok = lowest(terms, currencyStars)
	}
	if !ok {
		price, ok = lowest(terms, "") // the balance alone takes it, in its currency
	}
	if !ok {
		return ""
	}
	shown := w.Price(price.Minor, price.Currency)
	if len(terms) > 1 {
		return fmt.Sprintf(w.PriceFrom, shown)
	}
	return shown
}

// lowest is the lowest price of terms in currency, "" for any: a balance has but one.
func lowest(terms []api.Offer, currency string) (api.Money, bool) {
	var low api.Money
	found := false
	for _, o := range terms {
		for _, p := range o.Prices {
			if (currency == "" || p.Amount.Currency == currency) && (!found || p.Amount.Minor < low.Minor) {
				low, found = p.Amount, true
			}
		}
	}
	return low, found
}
