package notice

import (
	"strconv"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
)

// stateOff is what events.yaml calls a subscription that is turned off (bottext.Off).
const stateOff = "off"

// Body is a notice as the holder gets it (events.yaml, notices).
type Body struct {
	Type string `json:"type"`
	TgID int64  `json:"tg_id"`
	User int64  `json:"user,omitempty"`
	// Interaction and Account come together.
	Interaction string `json:"interaction,omitempty"`
	Account     string `json:"account,omitempty"`
	TariffID    int64  `json:"tariff_id,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	State       string `json:"state,omitempty"`
	// Vars are the variables of the text: a string each, or an account.Money.
	Vars          map[string]any `json:"vars"`
	Created       bool           `json:"created,omitempty"`
	Disabled      bool           `json:"disabled,omitempty"`
	PackageOffers bool           `json:"package_offers,omitempty"`
}

// about is a body that tells of the subscription of c; false when the account of c does not have it
// now: it is gone, or somebody else's.
func (r *round) about(c candidate) (Body, subscription, bool) {
	b := Body{Vars: map[string]any{}}
	s, there := r.subscriptions[c.UserID]
	if !there || s.owner != c.TgID {
		return b, subscription{}, false
	}
	b.User, b.TariffID, b.State = s.user.ID, s.user.TariffID.Int64, string(s.told.State)
	if s.told.State == bottext.Off {
		b.State = stateOff
	}
	if !s.told.ExpiresAt.IsZero() {
		b.ExpiresAt = s.told.ExpiresAt.UTC().Format(time.RFC3339)
	}
	for name, value := range r.words.Vars(s.told, r.now) {
		b.Vars[name] = value
	}
	return b, s, true
}

// paid thanks for a payment. A subscription that is gone has nothing to be thanked for.
func (r *round) paid(c candidate) (Body, bool) {
	b, s, ok := r.about(c)
	b.pay(c.payment, s)
	b.Created = c.payment.Created
	return b, ok
}

// refunded says the money is back even when what it paid for is gone.
func (r *round) refunded(c candidate) (Body, bool) {
	b, s, ok := r.about(c)
	b.pay(c.payment, s)
	b.Disabled = ok && c.payment.Disabled
	return b, true
}

// pay adds the variables of a payment for s, the zero one when it is not to be told of.
func (b *Body) pay(p events.Payment, s subscription) {
	b.bought(p.Kind, p.TariffName, p.Amount, p.Currency)
	if limit := s.told.DeviceLimit; p.Kind == model.KindDevice && limit != nil {
		b.Vars["device_limit"] = strconv.FormatInt(*limit, 10)
	}
}

func (b *Body) bought(kind, title string, amount int64, currency string) {
	b.Vars["kind"], b.Vars["amount"] = kind, account.MoneyOf(amount, currency)
	if title != "" {
		b.Vars["title"] = title
	}
}

func (r *round) notGiven(c candidate) (Body, bool) {
	b := Body{Vars: map[string]any{}}
	b.bought(model.KindTrial, r.tariffs[c.notGiven.TariffID], c.notGiven.Amount, c.notGiven.Currency)
	return b, true
}

func (r *round) topup(c candidate) (Body, bool) {
	t := c.topup
	b := Body{Vars: map[string]any{"amount": account.MoneyOf(t.Amount, t.Currency), "balance": account.MoneyOf(t.Balance, t.Currency), "status": t.Status}}
	if t.Reason != "" {
		b.Vars["reason"] = t.Reason
	}
	return b, true
}

// confirmed tells the account of c that the subscription is its own now, or, after an unlink, that it
// is not any more.
func (r *round) confirmed(c candidate) (Body, bool) { return r.settled(c, !c.settled.Unlink) }

// declined tells the account of c that the owner kept the subscription, or, of an unlink, that it did
// itself.
func (r *round) declined(c candidate) (Body, bool) { return r.settled(c, c.settled.Unlink) }

// settled is a body about the subscription of c: as it is now when the answer left it with the account
// of c (its), else with nothing of it but the name.
func (r *round) settled(c candidate, its bool) (Body, bool) {
	if its {
		b, _, ok := r.about(c)
		return b, ok
	}
	s, there := r.subscriptions[c.UserID]
	return Body{User: c.UserID, Vars: map[string]any{"name": s.told.Name}}, there
}

// reminder tells of a term or of traffic that runs out, while it is so.
func (r *round) reminder(c candidate) (Body, bool) {
	b, s, ok := r.about(c)
	if !ok || !r.due(c, s) {
		return b, false
	}
	if c.Type == events.Traffic90 || c.Type == events.Traffic100 {
		b.PackageOffers = s.told.State != bottext.Expired && r.offers.fit(s.user)
	}
	return b, true
}

// due: what c reminds of is still so, by the rules it was told by (ClaimNotices): the subscription is
// on, its term is the one the event names, or its traffic is of that period and as far used, with no
// package left.
func (r *round) due(c candidate, s subscription) bool {
	u := s.user
	switch {
	case s.told.State == bottext.Off:
		return false
	case c.Type == events.UserExpiring:
		return u.ExpiresAt.Valid && u.ExpiresAt.Int64 == c.due.ExpiresAt && r.now.Unix() < c.due.ExpiresAt
	case c.Type == events.UserExpired:
		return u.ExpiresAt.Valid && u.ExpiresAt.Int64 == c.due.ExpiresAt
	}
	if !u.TrafficLimit.Valid || u.PeriodStart != c.due.PeriodFrom || s.told.Packages > 0 {
		return false
	}
	threshold := u.TrafficLimit.Int64
	if c.Type == events.Traffic90 {
		threshold -= threshold / 10
	}
	return s.told.Used >= threshold
}
