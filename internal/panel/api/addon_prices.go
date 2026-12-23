package api

import (
	"context"
	"database/sql"
	"fmt"
	"math/big"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// What an addon with catalog:write sells, and for how much (operations/catalog.yaml, §4.6): a
// price is within the bounds the admin set for its currency, of 30 days of a tariff and of a GiB
// of a package, and a tariff has an end and a limit of traffic.

const (
	scopeCatalogWrite          = "catalog:write"
	budgetPricePer30Days       = "price_per_30d_bounds"
	budgetPackagePerGiB        = "package_price_per_gib_bounds"
	currencyRub                = "RUB"
	currencyStars              = "XTR"
	priceMonthDays             = 30
	bytesPerGiB          int64 = 1 << 30
)

func init() {
	addonReckons("create-tariff", "update-tariff", "create-package", "update-package", "create-users-batch")
}

// goods are what a price buys: amount of what the bounds are given for unit of. A tariff's term is
// 90 days with the bounds of 30, a package is 10 GiB in bytes with the bounds of one.
type goods struct{ amount, unit int64 }

// addonTariffClosed refuses an addon a body that makes a tariff unlimited or endless, or sets of it
// what goes further than its price: the servers, the group, the pools and the gifts hold for every
// client of the tariff at once, and one more device has no bounds of its own.
func addonTariffClosed(ctx context.Context, b tariffBody) error {
	if _, ok := v3auth.PrincipalOf(ctx); !ok {
		return nil
	}
	for _, closed := range []struct {
		set   bool
		field string
	}{
		{b.TrafficLimit == nil, "traffic_limit"}, // left out, it takes the limit off
		// A limit nobody reaches is none: the most one grant of traffic gives is the most of a tariff.
		{b.TrafficLimit != nil && *b.TrafficLimit > domain.MaxGrantBytes, "traffic_limit"},
		{b.DurationDays == 0, "duration_days"},
		{b.Gifts != nil, "gifts"},
		{b.GroupID != nil, "group_id"},
		{b.Servers != nil, "servers"},
		{b.Pools != nil, "pools"},
		{b.ExtraDevices != nil, "extra_devices"},
	} {
		if closed.set {
			return addonPastBudget("body."+closed.field, budgetPricePer30Days)
		}
	}
	for i, t := range b.Terms {
		if t.Days == 0 {
			return addonPastBudget(fmt.Sprintf("body.terms[%d].days", i), budgetPricePer30Days)
		}
	}
	return nil
}

// addonTariffPrices refuses an addon a tariff one of whose terms, the terms it is left with after
// the body b, is sold past the bounds: a term the body does not name counts too.
func addonTariffPrices(p v3auth.Principal, b tariffBody, terms []domain.Term) error {
	bounds := p.Ranges[scopeCatalogWrite][budgetPricePer30Days]
	for i, t := range terms {
		field := pricePastBounds(bounds, t.PriceRub, t.PriceStars, goods{amount: termDaysSold(b, t.Days), unit: priceMonthDays})
		switch {
		case field == "":
		case b.Terms != nil:
			return addonPastBudget(fmt.Sprintf("body.terms[%d].%s", i, field), budgetPricePer30Days)
		case i > 0: // kept as it was
			return addonPastBudget("body.terms", budgetPricePer30Days)
		default:
			return addonPastBudget("body."+field, budgetPricePer30Days)
		}
	}
	return nil
}

// termDaysSold is how long a term of days lasts: with a billing day it is whole months, so one of
// 45 days is sold for two.
func termDaysSold(b tariffBody, days int64) int64 {
	if b.BillingDay == nil {
		return days
	}
	return int64(model.TermMonths(days)) * priceMonthDays
}

// pricePastBounds is the field of the price that is past the bounds, "" when none. A currency
// without bounds takes no price. What has no price at all is given for nothing, and that only a
// minimum of zero allows.
func pricePastBounds(bounds v3auth.PriceRanges, rub, stars sql.NullInt64, g goods) string {
	if g.amount <= 0 { // endless: no price of a month there is
		return "price_rub"
	}
	if !rub.Valid && !stars.Valid {
		for _, b := range bounds {
			if b.Min == 0 {
				return ""
			}
		}
		return "price_rub"
	}
	if rub.Valid && !withinBounds(bounds, currencyRub, rub.Int64, g) {
		return "price_rub"
	}
	if stars.Valid && !withinBounds(bounds, currencyStars, stars.Int64, g) {
		return "price_stars"
	}
	return ""
}

// withinBounds compares price × unit with the bounds × amount: nothing is divided, so no
// remainder moves a bound, and the products are past int64.
func withinBounds(bounds v3auth.PriceRanges, currency string, price int64, g goods) bool {
	b, ok := bounds[currency]
	if !ok {
		return false
	}
	times := func(x, y int64) *big.Int { return new(big.Int).Mul(big.NewInt(x), big.NewInt(y)) }
	sold := times(price, g.unit)
	return sold.Cmp(times(b.Min, g.amount)) >= 0 && sold.Cmp(times(b.Max, g.amount)) <= 0
}

// addonTariffApproved holds the tariff an addon writes to the bounds and the texts the admin lets
// it, in the transaction that writes it; was is the tariff before, the zero one for a new tariff.
func addonTariffApproved(ctx context.Context, b tariffBody, terms []domain.Term, was db.Tariff) error {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil
	}
	if err := addonTariffPrices(p, b, terms); err != nil {
		return err
	}
	if err := addonTariffTexts(b, was); err != nil {
		return err
	}
	action.Checked(ctx)
	return nil
}

// addonPackageApproval is what holds the package an addon writes to the bounds and the texts the
// admin lets it, in the transaction that writes it; nil for anyone else.
func addonPackageApproval(ctx context.Context) func(ctx context.Context, in domain.PackageInput, was db.TrafficPackage) error {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil
	}
	return func(ctx context.Context, in domain.PackageInput, was db.TrafficPackage) error {
		bounds := p.Ranges[scopeCatalogWrite][budgetPackagePerGiB]
		if field := pricePastBounds(bounds, in.PriceRub, in.PriceStars, goods{amount: in.Bytes, unit: bytesPerGiB}); field != "" {
			return addonPastBudget("body."+field, budgetPackagePerGiB)
		}
		if err := addonCatalogText("name", in.Name, was.Name); err != nil {
			return err
		}
		action.Checked(ctx)
		return nil
	}
}
