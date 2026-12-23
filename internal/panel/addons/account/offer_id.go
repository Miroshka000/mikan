package account

import (
	"strconv"
	"strings"

	"mikan/internal/panel/billing"
)

// OfferRef is what an offer id names. An id of a tariff is the same for a new subscription and for a
// renewal: Kind is billing.KindNew, and it is the subscription bought for that makes it a renewal.
type OfferRef struct {
	Kind      string
	TariffID  int64
	TermDays  int64
	PackageID int64
}

// ParseOffer reads the id billing.OfferID gives. Any other text is ErrNotFound, another spelling of a
// number ("t_03_30") too. That the panel sells what it names now is billing's to say.
func ParseOffer(id string) (OfferRef, error) {
	ref := OfferRef{Kind: id}
	kind, numbers, _ := strings.Cut(id, "_")
	switch kind {
	case "t":
		tariff, days, _ := strings.Cut(numbers, "_")
		ref = OfferRef{Kind: billing.KindNew, TariffID: number(tariff), TermDays: number(days)}
	case "p":
		ref = OfferRef{Kind: billing.KindPackage, PackageID: number(numbers)}
	case "d":
		ref = OfferRef{Kind: billing.KindDevice}
	}
	nameless := ref.Kind == billing.KindNew && ref.TariffID == 0 || ref.Kind == billing.KindPackage && ref.PackageID == 0
	if id == "" || nameless || billing.OfferID(ref.Kind, ref.TariffID, ref.TermDays, ref.PackageID) != id {
		return OfferRef{}, ErrNotFound
	}
	return ref, nil
}

// number is s as a number of an id; 0, which writes itself another way, for what is none.
func number(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
