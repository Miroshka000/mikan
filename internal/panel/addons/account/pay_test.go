package account_test

import (
	"testing"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/billing"
)

// Every offer is invoiced by every way to pay its prices name, for the very price offered: an address
// to pay at, but for the balance, which has paid.
func TestInvoiceOfEveryOffer(t *testing.T) {
	w := newWorld(t)
	w.subscription(buyer, w.plan)
	if _, err := w.billing.AdjustBalance(w.ctx, buyer, 1_000_000, 1, "gift"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{billing.KindNew, billing.KindRenew, billing.KindPackage, billing.KindDevice} {
		o := w.offers(buyer, 0, kind)[0]
		if len(o.Prices) != 3 {
			t.Fatalf("%s: the prices %+v", kind, o.Prices)
		}
		for _, price := range o.Prices {
			order, err := w.s.Order(w.ctx, buyer, account.Purchase{Kind: o.Kind, Offer: o.ID, User: o.User})
			must(t, err)
			got, err := w.s.Invoice(w.ctx, buyer, order, price.Method)
			must(t, err)
			paid := price.Method == billing.Balance
			if got.Payment == 0 || got.Amount != price.Amount || (got.Status == "paid") != paid || (got.PayURL == "") != paid || (got.ExpiresAt == nil) != paid {
				t.Errorf("%s by %s for %+v: %+v", o.ID, price.Method, price.Amount, got)
			}
		}
	}
}
