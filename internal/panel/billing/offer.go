package billing

import (
	"strconv"

	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// Kinds of a payment for a tariff, and what is no payment but is offered or told beside them.
const (
	KindNew   = "new"
	KindRenew = "renew"
	KindFree  = "free"  // the free plan (FreePlan)
	KindTopup = "topup" // a top-up of the balance, told as a payment made (events.PaymentCreated)
)

// OfferID names what the shop sells, in the events, the offers and the invoices of an account
// alike: a tariff for a term (t_<tariff>_<days>), a package (p_<package>), one more device (d),
// the trial (trial) and the free plan (free). It is short, for a button of Telegram holds 64
// bytes, and stays the same while what it names is sold. "" for a kind that is no offer.
func OfferID(kind string, tariffID, termDays, packageID int64) string {
	switch kind {
	case KindNew, KindRenew:
		return "t_" + strconv.FormatInt(tariffID, 10) + "_" + strconv.FormatInt(termDays, 10)
	case KindPackage:
		return "p_" + strconv.FormatInt(packageID, 10)
	case KindDevice:
		return "d"
	case model.KindTrial, KindFree:
		return kind
	}
	return ""
}

// offerOf is the offer payment p is for; "" when the payment no longer names it: its tariff or
// package is gone, or it was made before payments kept their term.
func offerOf(p db.Payment) string {
	switch p.Kind {
	case KindNew, KindRenew:
		if !p.TariffID.Valid || !p.TermDays.Valid {
			return ""
		}
	case KindPackage:
		if !p.PackageID.Valid {
			return ""
		}
	}
	return OfferID(p.Kind, p.TariffID.Int64, p.TermDays.Int64, p.PackageID.Int64)
}
