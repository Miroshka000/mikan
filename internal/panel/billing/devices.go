package billing

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Extra devices: the owner of a subscription buys one more place in the bot or the Mini
// App without renewing. The tariff puts the price on a place and caps how many may be
// bought. Config.ExtraDevicesKeep says how long they last: until the term ends (off), or
// on with every renewal, which is then priced with them (on). A tariff that prices its
// devices by the day (model.DevicePrices) has a place cost the days left of the term.
//
// An invoice holds for what it priced: one for a device keeps its days (Payment.TermDays), and
// one for a renewal the devices it keeps (Payment.KeptDevices). Paid when it would give more, the
// term extended since (deviceOutgrown) or devices bought since (renewalOutgrown), it is refused
// for good.

// KindDevice is a payment for one more device.
const KindDevice = model.KindDevice

var (
	ErrDevicesUnlimited = model.ErrDevicesUnlimited // the subscription has no device limit
	ErrDevicesMax       = model.ErrDevicesMax       // as many bought as the tariff allows

	// errDeviceTermExtended: the term of the subscription was extended after the invoice
	// priced its device by the day, so the payment would give the device for longer than it
	// pays for. It is not applied: the admin sees why and gives the money back.
	errDeviceTermExtended = errors.New(deviceTermExtended)

	// errRenewalDevicesAdded: a renewal would keep more bought devices than its invoice priced,
	// as devices were bought after it, so the payment would keep them unpaid. It is not applied:
	// the admin sees why and gives the money back.
	errRenewalDevicesAdded = errors.New(renewalDevicesAdded)
)

// renewalDevicesAdded is the error a renewal refused so keeps (errRenewalDevicesAdded). It is
// refused for good, as an outgrown device is (deviceTermExtended): the admin was told to refund
// it, and the reconcile pass leaves it alone.
const renewalDevicesAdded = "renewal_devices_added"

// deviceTermExtended is the error a device payment refused so keeps (errDeviceTermExtended).
// It is refused for good: the days left fall as time goes, and the payment, tried again, would
// give the device once they fell to those priced, though the admin was told to refund it. The
// reconcile pass leaves it alone, and a report of it repeated is refused again (applyDevice).
const deviceTermExtended = "device_term_extended"

// DeviceOffer is one more device for a subscription, with the prices the available
// providers take.
type DeviceOffer struct {
	Limit  int64 // the places the subscription has now
	Extra  int64 // how many of them were bought
	Max    int64 // how many the tariff lets buy
	Stars  int64
	Rub    int64 // kopecks
	Keep   bool  // they stay with renewals; else until ExpiresAt
	Expiry sql.NullInt64
}

// DeviceOfferFor says whether the owner of userID may buy one more device now, and for
// how much. ok is false when there is nothing to offer: selling off, no price on the
// tariff, no limit, or the cap reached (err tells which of the last two).
func (s *Service) DeviceOfferFor(ctx context.Context, userID int64) (o DeviceOffer, av Available, ok bool, err error) {
	av = s.Available(ctx)
	if !av.Any() {
		return o, av, false, nil
	}
	q := s.d.Store.Q
	u, err := q.GetUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return o, av, false, errUserGone
	}
	if err != nil || !u.TariffID.Valid || u.Status != "active" {
		return o, av, false, err
	}
	if u.ExpiresAt.Valid && store.Time(u.ExpiresAt.Int64).Before(s.d.Now()) {
		return o, av, false, nil
	}
	t, err := q.GetTariff(ctx, u.TariffID.Int64)
	if err != nil {
		return o, av, false, err
	}
	o = DeviceOffer{Extra: u.ExtraDevices, Max: t.DeviceExtraMax, Keep: s.Config(ctx).ExtraDevicesKeep, Expiry: u.ExpiresAt}
	stars, rub, _ := devicePrices(t, u, s.d.Now())
	o.Stars, o.Rub = av.prices(stars, rub)
	switch {
	case o.Stars == 0 && o.Rub == 0, t.DeviceExtraMax <= 0:
		return o, av, false, nil
	case !u.DeviceLimit.Valid:
		return o, av, false, ErrDevicesUnlimited
	case u.ExtraDevices >= t.DeviceExtraMax:
		o.Limit = u.DeviceLimit.Int64
		return o, av, false, ErrDevicesMax
	}
	o.Limit = u.DeviceLimit.Int64
	return o, av, true, nil
}

// DeviceRequest: the owner of subscription UserID buys one more device with Provider.
type DeviceRequest struct {
	TgID     int64
	UserID   int64
	Provider string
}

// DeviceInvoice opens a payment for one more device. Only the subscription's owner buys
// for it; an open invoice for the same purchase made in the last minutes is returned again.
// Promo codes do not apply to it.
func (s *Service) DeviceInvoice(ctx context.Context, req DeviceRequest) (db.Payment, error) {
	q := s.d.Store.Q
	if link, err := q.GetTgLink(ctx, req.UserID); err != nil || link.TgID != req.TgID {
		return db.Payment{}, ErrNotYours
	}
	o, av, ok, err := s.DeviceOfferFor(ctx, req.UserID)
	if err != nil {
		return db.Payment{}, err
	}
	if !ok {
		return db.Payment{}, ErrNotForSale
	}
	u, err := q.GetUser(ctx, req.UserID)
	if err != nil {
		return db.Payment{}, err
	}
	t, err := q.GetTariff(ctx, u.TariffID.Int64)
	if err != nil {
		return db.Payment{}, err
	}
	now := s.d.Now()
	stars, rub, days := devicePrices(t, u, now)
	amount, currency, ok := av.price(req.Provider, stars, rub)
	if !ok {
		return db.Payment{}, ErrProviderOff
	}
	unlock, err := s.lockBuyer(ctx, req.TgID)
	if err != nil {
		return db.Payment{}, err
	}
	defer unlock()
	lang, _ := s.d.Settings.Lang(ctx)
	title := model.DescribeDevice(lang)
	userID := sql.NullInt64{Int64: req.UserID, Valid: true}
	tariffID := sql.NullInt64{Int64: t.ID, Valid: true}
	pay, open, err := s.newPayment(ctx, req.TgID, now,
		func(q *db.Queries) ([]db.Payment, error) {
			return q.FindOpenPayments(ctx, db.FindOpenPaymentsParams{TgID: req.TgID, TariffID: tariffID, Provider: req.Provider, Kind: KindDevice,
				UserID: req.UserID, Since: now.Add(-invoiceReuse).Unix(), RepeatSince: now.Add(-balanceRepeat).Unix()})
		},
		func(q *db.Queries, existing db.Payment) (bool, error) {
			return existing.Amount == amount && existing.TermDays == days, nil
		},
		func(q *db.Queries) (db.Payment, error) {
			return q.CreatePayment(ctx, db.CreatePaymentParams{Provider: req.Provider, Payload: secure.Token(32), TgID: req.TgID, Kind: KindDevice,
				UserID: userID, TariffID: tariffID, TariffName: title, Amount: amount, Currency: currency, CreatedAt: now.Unix(), TermDays: days})
		})
	if err != nil || open {
		return pay, err
	}
	return s.openPayment(ctx, pay, title, model.DescribeDeviceOffer(o.Model(), lang))
}

// devicePrices are the prices of one more device of subscription u on its tariff t at now, and
// the days they are for: by the day, the days left of its term (deviceDays), which its invoice
// keeps; otherwise the tariff's prices, for no days (unset), as for a term without an end.
func devicePrices(t db.Tariff, u db.User, now time.Time) (stars, rub, days sql.NullInt64) {
	n := deviceDays(u.ExpiresAt, now)
	stars, rub = model.DevicePrices(model.Tariff(t), n)
	if t.DevicePriceByDays && n > 0 {
		days = sql.NullInt64{Int64: n, Valid: true}
	}
	return stars, rub, days
}

// deviceDays are the days of a term ending at expires that a device bought at now pays for:
// those left, a day begun counted whole, model.DeviceMinDays at least; 0 for a term without an
// end, which a device is bought for at its price.
func deviceDays(expires sql.NullInt64, now time.Time) int64 {
	if !expires.Valid {
		return 0
	}
	const day = int64(24 * time.Hour / time.Second)
	left := expires.Int64 - now.Unix()
	return max((left+day-1)/day, model.DeviceMinDays)
}

// deviceOutgrown says whether the device that pay is for would now be given for more days than
// its invoice priced: the subscription u was renewed, given days or left without an end since.
// A day more is let through, as a term that waits for its first connection moves its end on as
// time goes (domain.SlideWaiting), never by a whole day, and a day begun counts whole. A device
// priced as one price (no days kept) is never outgrown.
func deviceOutgrown(pay db.Payment, u db.User, now time.Time) bool {
	if !pay.TermDays.Valid || pay.TermDays.Int64 <= 0 {
		return false
	}
	return !u.ExpiresAt.Valid || deviceDays(u.ExpiresAt, now) > pay.TermDays.Int64+1
}

// renewalOutgrown says whether renewal pay would now keep more devices bought on top of its tariff
// than its invoice priced (Payment.KeptDevices) on subscription u: devices bought since, or made
// to stay with renewals since (cfg). Fewer are kept for what was paid, and nothing is had for
// less. An invoice made before it kept the count is never outgrown.
func renewalOutgrown(pay db.Payment, u db.User, cfg model.Config) bool {
	return pay.KeptDevices.Valid && model.KeptDevices(cfg, model.User(u), pay.TariffID.Int64) > pay.KeptDevices.Int64
}

// renewalOnSale: renewal p keeps no more bought devices than its invoice priced (Telegram's
// pre-checkout). A subscription deleted since is made anew, without them.
func (s *Service) renewalOnSale(ctx context.Context, p db.Payment) error {
	if p.Kind != KindRenew || !p.UserID.Valid || !p.KeptDevices.Valid {
		return nil
	}
	u, err := s.d.Store.Q.GetUser(ctx, p.UserID.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if renewalOutgrown(p, u, s.Config(ctx).Model()) {
		return errRenewalDevicesAdded
	}
	return nil
}

// deviceOnSale: the device of a payment can still be bought, for the days it was priced for
// (Telegram's pre-checkout).
func (s *Service) deviceOnSale(ctx context.Context, pay db.Payment) error {
	if !pay.UserID.Valid {
		return ErrNotForSale
	}
	if _, _, ok, err := s.DeviceOfferFor(ctx, pay.UserID.Int64); err != nil || !ok {
		return ErrNotForSale
	}
	u, err := s.d.Store.Q.GetUser(ctx, pay.UserID.Int64)
	if err != nil {
		return err
	}
	if deviceOutgrown(pay, u, s.d.Now()) {
		return errDeviceTermExtended
	}
	return nil
}

// applyDevice gives the paid device to the payment's subscription on q's transaction. A
// device bought over the cap (two invoices paid at once) still applies: it is paid for. One the
// term has outgrown since its invoice (deviceOutgrown) does not: it would be had for less, and
// it stays refused (deviceTermExtended).
func (s *Service) applyDevice(ctx context.Context, q *db.Queries, pay db.Payment) (db.User, error) {
	if pay.Error == deviceTermExtended {
		return db.User{}, errDeviceTermExtended // refused already: it waits for its refund
	}
	if !pay.UserID.Valid {
		return db.User{}, errUserGone
	}
	u, err := q.GetUser(ctx, pay.UserID.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errUserGone
	}
	if err != nil {
		return u, err
	}
	if deviceOutgrown(pay, u, s.d.Now()) {
		return u, errDeviceTermExtended
	}
	until := u.ExpiresAt
	if cfg, err := s.LoadConfig(ctx); err != nil {
		return u, err
	} else if cfg.ExtraDevicesKeep {
		until = sql.NullInt64{}
	}
	return q.AddUserExtraDevice(ctx, db.AddUserExtraDeviceParams{Until: until, UpdatedAt: s.d.Now().Unix(), ID: u.ID})
}

// plus is a price with more on top; no price stays none.
func plus(price sql.NullInt64, more int64) sql.NullInt64 {
	if price.Valid {
		price.Int64 += more
	}
	return price
}
