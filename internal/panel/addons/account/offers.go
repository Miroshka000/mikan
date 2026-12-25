package account

import (
	"context"
	"errors"
	"slices"
	"time"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// Offer is one thing the account may buy or take now.
type Offer struct {
	ID       string `json:"id" doc:"Постоянный id: t_<тариф>_<дней>, p_<пакет>, d, trial, free"`
	Kind     string `json:"kind" enum:"new,renew,package,device,trial,free"`
	User     int64  `json:"user,omitempty" doc:"Чья подписка: у renew, package и device"`
	TariffID int64  `json:"tariff_id,omitempty"`
	TermDays *int64 `json:"term_days,omitempty" doc:"Срок тарифа в днях; 0 — без срока"`
	// FirstTerm and ChangesTariff are of a tariff on sale alone.
	FirstTerm     bool         `json:"first_term,omitempty" doc:"Первый срок тарифа"`
	ChangesTariff bool         `json:"changes_tariff,omitempty" doc:"Продление переведёт подписку на этот тариф с другого"`
	Title         string       `json:"title"`
	Description   string       `json:"description,omitempty" doc:"Текст админа о тарифе: простой текст с переводами строк"`
	Summary       string       `json:"summary" doc:"Срок и пределы одной строкой на языке бота"`
	Contents      []string     `json:"contents,omitempty" doc:"Состав тарифа: группы серверов и подарки, по строке"`
	Device        *OfferDevice `json:"device,omitempty" doc:"У kind=device"`
	Prices        []OfferPrice `json:"prices" doc:"Цена у каждого способа оплаты; пусто — платить не нужно"`
}

// OfferDevice is what one more device adds to.
type OfferDevice struct {
	Limit  int64      `json:"limit" doc:"Предел устройств сейчас"`
	Bought int64      `json:"bought" doc:"Сколько мест куплено"`
	Max    int64      `json:"max" doc:"Сколько мест можно купить"`
	Kept   bool       `json:"kept" doc:"Место остаётся при продлении"`
	Until  *time.Time `json:"until" doc:"До какого числа место, если оно не остаётся; null — без срока"`
}

// sale is one call of Offers: who asks and in which language it is answered.
type sale struct {
	s    *Service
	tgID int64
	lang string
	// links is how many subscriptions the account has, users those the offers are for. Of a narrowed
	// sale links is not counted: it sells nothing new.
	links int
	users []db.User
	// narrowed: the offers are for one subscription, and what is for none is left out.
	narrowed bool
}

// Offers are what the account tgID may buy or take now, of kinds (billing.Kind*); without any the
// renewals and the new subscriptions, and the trial for an account the admin tests it with. With userID they are the offers for that subscription alone,
// ErrNotFound when it is not the account's. The number of queries goes by the subscriptions, of which
// an account has up to model.MaxLinks, and never by the tariffs.
func (s *Service) Offers(ctx context.Context, tgID, userID int64, kinds []string) ([]Offer, error) {
	c := sale{s: s, tgID: tgID, lang: s.d.Lang(ctx), narrowed: userID != 0}
	if c.narrowed {
		u, err := s.Owned(ctx, tgID, userID)
		if err != nil {
			return nil, err
		}
		c.users = []db.User{u}
	} else {
		var err error
		if c.users, err = s.d.Store.Q.ListTgLinksOf(ctx, tgID); err != nil {
			return nil, err
		}
		c.links = len(c.users)
	}
	return c.offers(ctx, kinds)
}

// offers are the offers of kinds, those Offers names without any. An account that tests the trial takes
// it beside the subscriptions it has, and a menu must not ask for the trial of every subscriber apart.
func (c sale) offers(ctx context.Context, kinds []string) ([]Offer, error) {
	cfg := c.s.d.Billing.Config(ctx)
	if len(kinds) == 0 {
		kinds = []string{billing.KindRenew, billing.KindNew}
		if cfg.IsTrialTester(c.tgID) {
			kinds = append(kinds, model.KindTrial)
		}
	}
	out := []Offer{}
	if renew, fresh := slices.Contains(kinds, billing.KindRenew), slices.Contains(kinds, billing.KindNew); renew || fresh {
		tariffs, err := c.tariffs(ctx, cfg.Model(), renew, fresh)
		if err != nil {
			return nil, err
		}
		out = append(out, tariffs...)
	}
	for _, more := range []struct {
		kind   string
		offers func(ctx context.Context) ([]Offer, error)
	}{{billing.KindPackage, c.packages}, {billing.KindDevice, c.devices}, {model.KindTrial, c.trial}, {billing.KindFree, c.free}} {
		if !slices.Contains(kinds, more.kind) {
			continue
		}
		offers, err := more.offers(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, offers...)
	}
	return out, nil
}

// tariffs are the tariffs on sale for each of the subscriptions (renew) and for a new one (fresh),
// which is sold while the admin lets new buyers in and the account has room for it.
func (c sale) tariffs(ctx context.Context, cfg model.Config, renew, fresh bool) ([]Offer, error) {
	onSale, av, err := c.s.d.Billing.Offers(ctx)
	if err != nil {
		return nil, err
	}
	tills := c.s.tills(ctx, av, c.lang)
	var out []Offer
	if renew {
		for _, u := range c.users {
			for _, o := range onSale {
				extras := func(days int64) (int64, int64) {
					return model.RenewalExtras(cfg, model.User(u), model.Tariff(o.Tariff), days)
				}
				for _, v := range c.terms(o, tills, extras) {
					v.Kind, v.User = billing.KindRenew, u.ID
					v.ChangesTariff = u.TariffID.Valid && u.TariffID.Int64 != o.Tariff.ID
					out = append(out, v)
				}
			}
		}
	}
	if fresh && !c.narrowed && cfg.AllowNew && c.links < model.MaxLinks {
		for _, o := range onSale {
			out = append(out, c.terms(o, tills, nil)...)
		}
	}
	return out, nil
}

// terms are the terms of o as offers of a new subscription. With extras they are a renewal's: a
// price goes up by what the bought devices that a renewal keeps cost for the term (extras of its
// days), before it is turned into the currency of a way to pay, as in the invoice.
func (c sale) terms(o billing.Offer, tills []till, extras func(days int64) (stars, rub int64)) []Offer {
	contents := model.DescribeContents(o.Model(), c.lang)
	out := make([]Offer, 0, len(o.Terms))
	for _, t := range o.Terms {
		var moreStars, moreRub int64
		if extras != nil {
			moreStars, moreRub = extras(t.Days)
		}
		prices := pricesOf(tills, plus(t.Stars, moreStars), plus(t.Rub, moreRub))
		v := offerOf(TariffText(o.Tariff, t.Days, c.lang))
		v.ID, v.Kind = billing.OfferID(billing.KindNew, o.Tariff.ID, t.Days, 0), billing.KindNew
		v.TariffID, v.TermDays = o.Tariff.ID, &t.Days
		v.FirstTerm, v.Contents, v.Prices = t.Days == o.First, contents, prices
		out = append(out, v)
	}
	return out
}

// plus is a price with more on top; no price stays none.
func plus(price, more int64) int64 {
	if price == 0 {
		return 0
	}
	return price + more
}

// packages are the traffic packages each of the subscriptions can use.
func (c sale) packages(ctx context.Context) ([]Offer, error) {
	var (
		out   []Offer
		tills []till // the same for every subscription
	)
	for _, u := range c.users {
		packages, av, err := c.s.d.Billing.PackageOffers(ctx, u.ID)
		if errors.Is(err, ErrNotFound) {
			continue // deleted a moment ago
		}
		if err != nil {
			return nil, err
		}
		if tills == nil {
			tills = c.s.tills(ctx, av, c.lang)
		}
		for _, p := range packages {
			v := offerOf(PackageText(p, c.lang))
			v.ID, v.Kind = billing.OfferID(billing.KindPackage, 0, 0, p.Package.ID), billing.KindPackage
			v.User, v.Prices = u.ID, pricesOf(tills, p.Stars, p.Rub)
			out = append(out, v)
		}
	}
	return out, nil
}

// devices are one more device for each of the subscriptions that may have it.
func (c sale) devices(ctx context.Context) ([]Offer, error) {
	var (
		out   []Offer
		tills []till // the same for every subscription
	)
	for _, u := range c.users {
		o, av, ok, err := c.s.d.Billing.DeviceOfferFor(ctx, u.ID)
		if _, refused := model.Refusal(err); err != nil && !refused {
			return nil, err
		}
		if !ok {
			continue
		}
		if tills == nil {
			tills = c.s.tills(ctx, av, c.lang)
		}
		v := offerOf(DeviceText(o, c.lang))
		v.ID, v.Kind = billing.OfferID(billing.KindDevice, 0, 0, 0), billing.KindDevice
		v.User, v.Prices = u.ID, pricesOf(tills, o.Stars, o.Rub)
		v.Device = &OfferDevice{Limit: o.Limit, Bought: o.Extra, Max: o.Max, Kept: o.Keep}
		if !o.Keep && o.Expiry.Valid {
			until := model.Time(o.Expiry.Int64)
			v.Device.Until = &until
		}
		out = append(out, v)
	}
	return out, nil
}

// trial is the trial the account may take, or buy when it has a price.
func (c sale) trial(ctx context.Context) ([]Offer, error) {
	b := c.s.d.Billing
	if c.narrowed {
		return nil, nil
	}
	if b.TrialOpen(ctx, c.tgID) {
		if t, ok := b.TrialTariff(ctx); ok {
			return []Offer{c.given(model.KindTrial, t)}, nil
		}
	}
	o, av, ok := b.TrialOffer(ctx, c.tgID)
	if !ok {
		return nil, nil
	}
	v := c.given(model.KindTrial, o.Tariff)
	v.Prices = pricesOf(c.s.tills(ctx, av, c.lang), o.Stars, o.Rub)
	return []Offer{v}, nil
}

// free is the free plan the account may take.
func (c sale) free(ctx context.Context) ([]Offer, error) {
	if c.narrowed {
		return nil, nil
	}
	o, ok := c.s.d.Billing.FreeOffer(ctx, c.tgID)
	if !ok {
		return nil, nil
	}
	return []Offer{c.given(billing.KindFree, o.Tariff)}, nil
}

// given is tariff t for its own term as an offer of kind that costs nothing.
func (c sale) given(kind string, t db.Tariff) Offer {
	v := offerOf(TariffText(t, t.DurationDays, c.lang))
	v.ID, v.Kind = billing.OfferID(kind, 0, 0, 0), kind
	v.TariffID, v.TermDays = t.ID, &t.DurationDays
	return v
}

func offerOf(t Text) Offer {
	return Offer{Title: t.Title, Summary: t.Summary, Description: t.Description, Prices: []OfferPrice{}}
}
