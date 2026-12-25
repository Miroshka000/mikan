package billing

import (
	"context"
	"database/sql"
	"errors"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// What the bot and the Mini App offer: the tariffs on sale with their terms, gifts and groups.

// Offer is a tariff on sale with the terms a buyer can pay for now. Stars and Rub are
// those of the first of Terms.
type Offer struct {
	Tariff db.Tariff
	Terms  []OfferTerm // at least one
	First  int64       // days of the tariff's first term, which Terms may not hold
	Stars  int64       // 0: not for Stars
	Rub    int64       // kopecks; 0: not for rubles
	// Groups are the server groups with servers in them, as the tariff has each; Gifts the
	// packages it gives with every payment. Both say what the tariff is made of.
	Groups []OfferGroup
	Gifts  []OfferGift
}

// OfferGroup is a server group as a tariff on sale has it.
// OfferGroup is a server group of a tariff on sale, as the bot and the Mini App list it.
type OfferGroup struct {
	Name  string `json:"name"`
	Mode  string `json:"mode"`            // domain.PoolMain, PoolOwn, PoolUnlimited, PoolClosed
	Limit int64  `json:"limit,omitempty"` // bytes, with PoolOwn
}

// OfferGift is a traffic package a tariff on sale gives with every payment.
type OfferGift struct {
	Package db.TrafficPackage
	Pool    string // the group's name; "" for the main traffic
}

// OfferTerm is a term of a tariff on sale with the prices the available providers take.
type OfferTerm struct {
	Days  int64
	Stars int64 // 0: not for Stars
	Rub   int64 // kopecks; 0: not for rubles
}

// Offers lists the tariffs a buyer can pay for now, each with the terms that have a price
// an available provider takes.
func (s *Service) Offers(ctx context.Context) ([]Offer, Available, error) {
	av := s.Available(ctx)
	out, err := s.offers(ctx, av)
	return out, av, err
}

// OffersFor are the Offers as subscription userID renews with them, priced as Invoice charges a
// renewal (renewing); userID 0, or a subscription gone: as they are.
func (s *Service) OffersFor(ctx context.Context, userID int64) ([]Offer, Available, error) {
	out, av, err := s.Offers(ctx)
	if err != nil || userID == 0 {
		return out, av, err
	}
	u, err := s.d.Store.Q.GetUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, av, nil
	}
	if err != nil {
		return nil, av, err
	}
	renewing(s.Config(ctx), u, out)
	return out, av, nil
}

// renewing puts on every term of offers what a renewal of u for it costs on top: the devices
// bought that stay with renewals, priced for the term (model.RenewalExtras), as Invoice adds them.
// A price that is 0 is not for sale and stays 0. A u of no tariff (a new subscription) adds nothing.
func renewing(cfg Config, u db.User, offers []Offer) {
	for i := range offers {
		o := &offers[i]
		for j := range o.Terms {
			t := &o.Terms[j]
			stars, rub := model.RenewalExtras(cfg.Model(), model.User(u), model.Tariff(o.Tariff), t.Days)
			t.Stars, t.Rub = onTop(t.Stars, stars), onTop(t.Rub, rub)
		}
		o.Stars, o.Rub = o.Terms[0].Stars, o.Terms[0].Rub
	}
}

// onTop is price with more on top; a price that is 0 is not for sale and stays 0.
func onTop(price, more int64) int64 {
	if price == 0 {
		return 0
	}
	return price + more
}

func (s *Service) offers(ctx context.Context, av Available) ([]Offer, error) {
	if !av.Any() {
		return nil, nil
	}
	ts, err := s.d.Store.Q.ListTariffsOnSale(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.d.Store.Q.ListAllTariffTerms(ctx)
	if err != nil {
		return nil, err
	}
	groups, gifts, err := s.contents(ctx, ts)
	if err != nil {
		return nil, err
	}
	var out []Offer
	for _, t := range ts {
		o := Offer{Tariff: t, Groups: groups[t.ID], Gifts: gifts[t.ID]}
		terms := domain.TariffTerms(t, rows)
		o.First = terms[0].Days
		for _, term := range terms {
			ot := OfferTerm{Days: term.Days}
			ot.Stars, ot.Rub = av.prices(term.PriceStars, term.PriceRub)
			if ot.Stars > 0 || ot.Rub > 0 {
				o.Terms = append(o.Terms, ot)
			}
		}
		if len(o.Terms) > 0 {
			o.Stars, o.Rub = o.Terms[0].Stars, o.Terms[0].Rub
			out = append(out, o)
		}
	}
	return out, nil
}

// contents reads what the tariffs ts are made of, by tariff id: their groups (only a group
// with a server of the tariff in it says anything to a buyer) and their gifts (only one that
// adds to a quota the tariff gives, domain.PackageForTariff: what a payment will grant). Each
// table is read once, whatever the number of tariffs.
func (s *Service) contents(ctx context.Context, ts []db.Tariff) (map[int64][]OfferGroup, map[int64][]OfferGift, error) {
	q := s.d.Store.Q
	pools, err := q.ListTrafficPools(ctx)
	if err != nil {
		return nil, nil, err
	}
	ins, err := q.ListInbounds(ctx)
	if err != nil {
		return nil, nil, err
	}
	servers, err := domain.LoadServerBook(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	tps, err := q.ListAllTariffPools(ctx)
	if err != nil {
		return nil, nil, err
	}
	byTariff := map[int64][]db.TariffPool{}
	for _, r := range tps {
		byTariff[r.TariffID] = append(byTariff[r.TariffID], r)
	}
	packages, err := q.ListTrafficPackages(ctx)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[int64]db.TrafficPackage, len(packages))
	for _, p := range packages {
		byID[p.ID] = p
	}
	giftIDs, err := domain.TariffGifts(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	names := map[int64]string{}
	for _, p := range pools {
		names[p.ID] = p.Name
	}
	groups, gifts := map[int64][]OfferGroup{}, map[int64][]OfferGift{}
	for _, t := range ts {
		serves := servers.OfTariff(t.ID).Groups(ins)
		groups[t.ID] = offerGroups(pools, byTariff[t.ID], serves)
		gifts[t.ID] = offerGifts(t, byTariff[t.ID], serves, giftIDs[t.ID], byID, names)
	}
	return groups, gifts, nil
}

// offerGroups are the groups of pools the servers of a tariff serve (serves), each in the
// mode the tariff's rows tariffPools give it.
func offerGroups(pools []db.TrafficPool, tariffPools []db.TariffPool, serves map[int64]bool) []OfferGroup {
	var out []OfferGroup
	for _, p := range pools {
		if serves[p.ID] {
			mode, limit := domain.TariffPoolMode(tariffPools, p.ID)
			out = append(out, OfferGroup{Name: p.Name, Mode: mode, Limit: limit.Int64})
		}
	}
	return out
}

// offerGifts are the packages ids of tariff t, looked up in byID, that a payment will grant:
// those not archived that add to a quota the tariff gives (domain.PackageForTariff, with its
// rows tariffPools and the groups serves), each with its group's name from names.
func offerGifts(t db.Tariff, tariffPools []db.TariffPool, serves map[int64]bool, ids []int64, byID map[int64]db.TrafficPackage, names map[int64]string) []OfferGift {
	var out []OfferGift
	for _, id := range ids {
		p, ok := byID[id]
		if !ok || p.Archived != 0 || !domain.PackageForTariff(t, tariffPools, p, serves) {
			continue
		}
		out = append(out, OfferGift{Package: p, Pool: names[p.PoolID.Int64]})
	}
	return out
}

// Term is the offer's term of so many days; nil days: the tariff's first term, the one an
// invoice without days is for (not there when no available provider takes its price).
func (o Offer) Term(days *int64) (OfferTerm, bool) {
	t, ok := o.Model().Term(days)
	return OfferTerm(t), ok
}
