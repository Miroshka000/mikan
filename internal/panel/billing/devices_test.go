package billing

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// deviceEnv: buyer 555's subscription on the sale tariff (3 devices), which sells up to
// two more devices at 40 Stars each.
func deviceEnv(t *testing.T) (*env, db.User) {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	u, err := e.s.d.Users.Create(ctx, domain.CreateInput{Name: "mine", TariffID: e.sale.ID})
	must(t, err)
	must(t, e.st.Q.LinkTg(ctx, db.LinkTgParams{UserID: u.ID, TgID: 555, CreatedAt: 1}))
	must(t, e.st.Q.SetTariffExtraDevices(ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: sql.NullInt64{Int64: 40, Valid: true}, DeviceExtraMax: 2, ID: e.sale.ID}))
	return e, u
}

func (e *env) buyDevice(user int64, charge string) db.Payment {
	e.t.Helper()
	ctx := context.Background()
	p, err := e.s.DeviceInvoice(ctx, DeviceRequest{TgID: 555, UserID: user, Provider: Stars})
	must(e.t, err)
	must(e.t, e.s.PreCheckout(ctx, 555, p.Payload, "XTR", p.Amount))
	must(e.t, e.s.StarsPaid(ctx, 555, p.Payload, charge, "XTR", p.Amount))
	return e.payment(p.ID)
}

// A device bought until the term ends: the limit grows by one up to the tariff's cap, a
// refund takes it back, and an early renewal keeps it only until that term is over.
func TestExtraDeviceForTheTerm(t *testing.T) {
	e, u := deviceEnv(t)
	ctx := context.Background()
	o, _, ok, err := e.s.DeviceOfferFor(ctx, u.ID)
	if err != nil || !ok || o.Limit != 3 || o.Stars != 40 || o.Keep {
		t.Fatalf("offer: %+v %v %v", o, ok, err)
	}
	if _, err := e.s.DeviceInvoice(ctx, DeviceRequest{TgID: 556, UserID: u.ID, Provider: Stars}); !errors.Is(err, ErrNotYours) {
		t.Fatalf("someone else's subscription: %v", err)
	}
	p := e.buyDevice(u.ID, "ch-d1")
	if p.Status != "applied" || p.Kind != KindDevice || p.Amount != 40 || p.TermDays.Valid {
		t.Fatalf("payment: %+v", p)
	}
	got, _ := e.st.Q.GetUser(ctx, u.ID)
	if got.DeviceLimit.Int64 != 4 || got.ExtraDevices != 1 || got.ExtraDevicesUntil != u.ExpiresAt {
		t.Fatalf("after one: limit %v extra %d until %v (term %v)", got.DeviceLimit, got.ExtraDevices, got.ExtraDevicesUntil, u.ExpiresAt)
	}
	second := e.buyDevice(u.ID, "ch-d2")
	if _, _, ok, err := e.s.DeviceOfferFor(ctx, u.ID); ok || !errors.Is(err, ErrDevicesMax) {
		t.Fatalf("over the cap: %v %v", ok, err)
	}
	if rv, err := e.s.Refund(ctx, second.ID); err != nil || rv.Action != "device" {
		t.Fatalf("refund: %+v %v", rv, err)
	}
	got, _ = e.st.Q.GetUser(ctx, u.ID)
	if got.DeviceLimit.Int64 != 4 || got.ExtraDevices != 1 {
		t.Fatalf("after the refund: %v %d", got.DeviceLimit, got.ExtraDevices)
	}

	renew := e.invoice(555, u.ID, Stars)
	if renew.Amount != 150 {
		t.Fatalf("a renewal costs the term alone: %d", renew.Amount)
	}
	must(t, e.s.PreCheckout(ctx, 555, renew.Payload, "XTR", renew.Amount))
	must(t, e.s.StarsPaid(ctx, 555, renew.Payload, "ch-r", "XTR", renew.Amount))
	// An early renewal: the place stays to the end of the term it was bought for.
	got, _ = e.st.Q.GetUser(ctx, u.ID)
	if got.DeviceLimit.Int64 != 4 || got.ExtraDevices != 1 || got.ExtraDevicesUntil != u.ExpiresAt || got.ExpiresAt.Int64 <= u.ExpiresAt.Int64 {
		t.Fatalf("an early renewal: limit %v extra %d until %v, term %v → %v", got.DeviceLimit, got.ExtraDevices, got.ExtraDevicesUntil, u.ExpiresAt, got.ExpiresAt)
	}
	// That term is over: the maintenance takes the place back, the new term goes on with the tariff's limit.
	clock := func() time.Time { return e.now }
	devices := domain.NewDevices(e.st, domain.NewPool(e.st, clock), noChanges{}, clock)
	e.now = time.Unix(u.ExpiresAt.Int64, 0)
	if n, err := devices.ExpireExtra(ctx); err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	got, _ = e.st.Q.GetUser(ctx, u.ID)
	if got.DeviceLimit.Int64 != 3 || got.ExtraDevices != 0 || got.ExtraDevicesUntil.Valid {
		t.Fatalf("the new term starts from the tariff: %v %d %v", got.DeviceLimit, got.ExtraDevices, got.ExtraDevicesUntil)
	}
}

// Devices that stay with renewals: bought without an end, priced into every renewal and
// kept by it.
func TestExtraDeviceKeptWithRenewals(t *testing.T) {
	e, u := deviceEnv(t)
	ctx := context.Background()
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, Config{Enabled: true, Stars: true, AllowNew: true, RenewResetsTraffic: true, ExtraDevicesKeep: true}))
	e.buyDevice(u.ID, "ch-k1")
	got, _ := e.st.Q.GetUser(ctx, u.ID)
	if got.DeviceLimit.Int64 != 4 || got.ExtraDevices != 1 || got.ExtraDevicesUntil.Valid {
		t.Fatalf("bought: %v %d %v", got.DeviceLimit, got.ExtraDevices, got.ExtraDevicesUntil)
	}
	renew := e.invoice(555, u.ID, Stars)
	if renew.Amount != 190 {
		t.Fatalf("a renewal with the device costs 150 + 40: %d", renew.Amount)
	}
	must(t, e.s.PreCheckout(ctx, 555, renew.Payload, "XTR", renew.Amount))
	must(t, e.s.StarsPaid(ctx, 555, renew.Payload, "ch-kr", "XTR", renew.Amount))
	got, _ = e.st.Q.GetUser(ctx, u.ID)
	if got.DeviceLimit.Int64 != 4 || got.ExtraDevices != 1 {
		t.Fatalf("the renewal keeps the device: %v %d", got.DeviceLimit, got.ExtraDevices)
	}
}

// A renewal's invoice keeps how many bought devices it priced. One opened before a device was
// bought and paid after it would keep that device unpaid: Telegram is not let take it, and one
// paid anyway is refused for good, for the admin's refund, even once the device is given back.
// A fresh invoice prices the device. One made before invoices kept the count applies as before.
func TestRenewalInvoiceOutgrownByADevice(t *testing.T) {
	e, u := deviceEnv(t)
	ctx := context.Background()
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, Config{Enabled: true, Stars: true, AllowNew: true, ExtraDevicesKeep: true}))
	stale := e.invoice(555, u.ID, Stars)
	if stale.Amount != 150 || stale.KeptDevices != (sql.NullInt64{Int64: 0, Valid: true}) {
		t.Fatalf("a renewal without devices: %d ★ keeping %v", stale.Amount, stale.KeptDevices)
	}
	device := e.buyDevice(u.ID, "ch-d1")
	before, _ := e.st.Q.GetUser(ctx, u.ID)
	if err := e.s.PreCheckout(ctx, 555, stale.Payload, "XTR", stale.Amount); !errors.Is(err, errRenewalDevicesAdded) {
		t.Fatalf("Telegram is let take a renewal that keeps a device it did not price: %v", err)
	}
	if err := e.s.StarsPaid(ctx, 555, stale.Payload, "ch-stale", "XTR", stale.Amount); !errors.Is(err, ErrRecorded) {
		t.Fatalf("a renewal paid that keeps a device it did not price: %v", err)
	}
	if p := e.payment(stale.ID); p.Status != PaymentPaid || p.Error != "renewal_devices_added" {
		t.Fatalf("it waits for the admin: %s %q", p.Status, p.Error)
	}
	if got, _ := e.st.Q.GetUser(ctx, u.ID); got.ExpiresAt != before.ExpiresAt || got.ExtraDevices != 1 {
		t.Fatalf("it renewed: ends %v, was %v; %d devices", got.ExpiresAt, before.ExpiresAt, got.ExtraDevices)
	}

	fresh := e.invoice(555, u.ID, Stars)
	if fresh.Amount != 190 || fresh.KeptDevices != (sql.NullInt64{Int64: 1, Valid: true}) {
		t.Fatalf("a fresh renewal costs 150 + 40: %d ★ keeping %v", fresh.Amount, fresh.KeptDevices)
	}
	must(t, e.s.PreCheckout(ctx, 555, fresh.Payload, "XTR", fresh.Amount))
	must(t, e.s.StarsPaid(ctx, 555, fresh.Payload, "ch-fresh", "XTR", fresh.Amount))
	if got, _ := e.st.Q.GetUser(ctx, u.ID); got.ExpiresAt == before.ExpiresAt || got.ExtraDevices != 1 {
		t.Fatalf("the fresh renewal keeps the device: ends %v, %d devices", got.ExpiresAt, got.ExtraDevices)
	}

	// The device given back, the stale renewal would keep no more than it priced: it stays refused,
	// through the reconcile pass and a report of it repeated.
	if _, err := e.s.Refund(ctx, device.ID); err != nil {
		t.Fatal(err)
	}
	e.s.Reconcile(ctx)
	if err := e.s.StarsPaid(ctx, 555, stale.Payload, "ch-stale", "XTR", stale.Amount); !errors.Is(err, ErrRecorded) {
		t.Fatalf("the stale renewal reported again: %v", err)
	}
	if p := e.payment(stale.ID); p.Status != PaymentPaid || p.Error != "renewal_devices_added" {
		t.Fatalf("the device given back, it no longer waits for the admin: %s %q", p.Status, p.Error)
	}

	// An invoice from before the count was kept is not checked: it keeps a device bought after it.
	old := e.invoice(555, u.ID, Stars)
	_, err := e.st.DB.ExecContext(ctx, "UPDATE payments SET kept_devices = NULL WHERE id = $1", old.ID)
	must(t, err)
	e.buyDevice(u.ID, "ch-d2")
	must(t, e.s.PreCheckout(ctx, 555, old.Payload, "XTR", old.Amount))
	must(t, e.s.StarsPaid(ctx, 555, old.Payload, "ch-old", "XTR", old.Amount))
	if p := e.payment(old.ID); p.Status != "applied" {
		t.Fatalf("an invoice from before: %s %q", p.Status, p.Error)
	}
	if got, _ := e.st.Q.GetUser(ctx, u.ID); got.ExtraDevices != 1 {
		t.Fatalf("it keeps the device bought after it: %d", got.ExtraDevices)
	}
}

// A subscription without a device limit has nothing to buy; nor one whose tariff sells no
// devices.
func TestExtraDeviceNotOffered(t *testing.T) {
	e, u := deviceEnv(t)
	ctx := context.Background()
	must(t, e.st.Q.SetTariffExtraDevices(ctx, db.SetTariffExtraDevicesParams{ID: e.sale.ID}))
	if _, _, ok, err := e.s.DeviceOfferFor(ctx, u.ID); ok || err != nil {
		t.Fatalf("no price, no offer: %v %v", ok, err)
	}
	must(t, e.st.Q.SetTariffExtraDevices(ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: sql.NullInt64{Int64: 40, Valid: true}, DeviceExtraMax: 2, ID: e.sale.ID}))
	_, err := e.st.DB.ExecContext(ctx, "UPDATE users SET device_limit = NULL WHERE id = $1", u.ID)
	must(t, err)
	if _, _, ok, err := e.s.DeviceOfferFor(ctx, u.ID); ok || !errors.Is(err, ErrDevicesUnlimited) {
		t.Fatalf("unlimited: %v %v", ok, err)
	}
}

// A tariff that prices its devices by the day: a device costs the days left of its term, a day
// begun counted whole and 7 days at least, rounded up to a whole star and, for a price in whole
// rubles, a whole ruble; the invoice charges what the offer says. A renewal that keeps the
// devices costs them for the days of its term, with no least days, and the offers of a renewal
// say what its invoice charges. A term without an end buys a device at its price.
func TestExtraDeviceByDays(t *testing.T) {
	e, u := deviceEnv(t)
	ctx := context.Background()
	price := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	// The balance takes rubles, so that the offers have both prices.
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, Config{Enabled: true, Stars: true, AllowNew: true, ExtraDevicesKeep: true,
		Balance: BalanceConfig{Enabled: true, Currency: "RUB", Details: "card 1234"}}))
	must(t, e.st.Q.SetTariffExtraDevices(ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: price(40), DevicePriceRub: price(4900),
		DeviceExtraMax: 2, DevicePriceByDays: true, ID: e.sale.ID}))
	if left := u.ExpiresAt.Int64 - e.now.Unix(); left != 30*24*3600 {
		t.Fatalf("the subscription's term: %d s left", left)
	}
	offer := func(stars, rub int64) {
		t.Helper()
		o, _, ok, err := e.s.DeviceOfferFor(ctx, u.ID)
		if err != nil || !ok || o.Stars != stars || o.Rub != rub {
			t.Fatalf("at %s: %d ★ %d kop. (%v, %v), want %d ★ %d kop.", e.now, o.Stars, o.Rub, ok, err, stars, rub)
		}
	}
	offer(40, 4900) // the whole term of 30 days: the price
	e.now = e.now.Add(13*24*time.Hour + time.Hour)
	offer(23, 2800) // 16 days and 23 hours left: 17 days, 22.67 ★ and 27.77 ₽ rounded up
	e.now = time.Unix(u.ExpiresAt.Int64, 0).Add(-2 * time.Hour)
	offer(10, 1200) // two hours left: 7 days, 9.33 ★ and 11.43 ₽ rounded up
	if p := e.buyDevice(u.ID, "ch-bd"); p.Amount != 10 || p.Status != "applied" || p.TermDays != (sql.NullInt64{Int64: 7, Valid: true}) {
		t.Fatalf("the invoice charges what the offer says, for the days it says: %+v", p)
	}

	must(t, domain.SetTariffTerms(ctx, e.st.Q, e.sale.ID, []domain.Term{
		{Days: 30, PriceStars: price(150), PriceRub: price(19900)},
		{Days: 3, PriceStars: price(20)},
		{Days: 90, PriceStars: price(400), PriceRub: price(49900)},
	}))
	for _, c := range []struct{ days, stars int64 }{{30, 150 + 40}, {3, 20 + 4}, {90, 400 + 120}} {
		p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, UserID: u.ID, TariffID: e.sale.ID, TermDays: days(c.days), Provider: Stars})
		if err != nil || p.Amount != c.stars {
			t.Fatalf("a renewal for %d days with the device: %d ★ (%v), want %d", c.days, p.Amount, err, c.stars)
		}
	}
	offers, _, err := e.s.OffersFor(ctx, u.ID)
	must(t, err)
	if len(offers) != 1 || len(offers[0].Terms) != 3 {
		t.Fatalf("offers of the renewal: %+v", offers)
	}
	// The 3-day term is not sold for rubles: the device's rubles do not put it on sale.
	want := []OfferTerm{{Days: 30, Stars: 190, Rub: 19900 + 4900}, {Days: 3, Stars: 24}, {Days: 90, Stars: 520, Rub: 49900 + 14700}}
	for i, term := range offers[0].Terms {
		if term != want[i] {
			t.Fatalf("offers of the renewal: %+v, want %+v", offers[0].Terms, want)
		}
	}
	if o := offers[0]; o.Stars != 190 || o.Rub != 24800 {
		t.Fatalf("the offer's own prices are its first term's: %+v", o)
	}
	fresh, _, err := e.s.OffersFor(ctx, 0)
	must(t, err)
	if fresh[0].Terms[2].Stars != 400 || fresh[0].Terms[2].Rub != 49900 {
		t.Fatalf("a new subscription pays the terms alone: %+v", fresh[0].Terms)
	}

	_, err = e.st.DB.ExecContext(ctx, "UPDATE users SET expires_at = NULL WHERE id = $1", u.ID)
	must(t, err)
	offer(40, 4900)
}

// A device priced by the day is bought for the days its invoice counted. A renewal paid before
// it makes the invoice pay for less than it would give: Telegram is told it is out of date, and
// a payment that comes all the same gives nothing and waits for the admin to refund it. A new
// invoice is priced for the renewed term.
func TestExtraDeviceInvoiceOutgrownByARenewal(t *testing.T) {
	e, u := deviceEnv(t)
	ctx := context.Background()
	must(t, e.st.Q.SetTariffExtraDevices(ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: sql.NullInt64{Int64: 40, Valid: true},
		DeviceExtraMax: 2, DevicePriceByDays: true, ID: e.sale.ID}))
	e.now = time.Unix(u.ExpiresAt.Int64, 0).Add(-2 * 24 * time.Hour)
	stale, err := e.s.DeviceInvoice(ctx, DeviceRequest{TgID: 555, UserID: u.ID, Provider: Stars})
	must(t, err)
	if stale.Amount != 10 || stale.TermDays != (sql.NullInt64{Int64: 7, Valid: true}) {
		t.Fatalf("two days left: %d ★ for %v days, want 10 ★ for 7", stale.Amount, stale.TermDays)
	}
	renew := e.invoice(555, u.ID, Stars)
	must(t, e.s.PreCheckout(ctx, 555, renew.Payload, "XTR", renew.Amount))
	must(t, e.s.StarsPaid(ctx, 555, renew.Payload, "ch-r", "XTR", renew.Amount))

	if err := e.s.PreCheckout(ctx, 555, stale.Payload, "XTR", stale.Amount); !errors.Is(err, errDeviceTermExtended) {
		t.Fatalf("Telegram is let take an invoice the renewal has outgrown: %v", err)
	}
	if err := e.s.StarsPaid(ctx, 555, stale.Payload, "ch-stale", "XTR", stale.Amount); !errors.Is(err, ErrRecorded) {
		t.Fatalf("a payment the renewal has outgrown: %v", err)
	}
	if p := e.payment(stale.ID); p.Status != PaymentPaid || p.Error != "device_term_extended" {
		t.Fatalf("it waits for the admin: %s %q", p.Status, p.Error)
	}
	if got, _ := e.st.Q.GetUser(ctx, u.ID); got.ExtraDevices != 0 || got.DeviceLimit.Int64 != 3 {
		t.Fatalf("it gave a device: %d, limit %v", got.ExtraDevices, got.DeviceLimit)
	}
	// 32 days left: 42.67 ★ rounded up.
	if p := e.buyDevice(u.ID, "ch-fresh"); p.Status != "applied" || p.Amount != 43 || p.TermDays != (sql.NullInt64{Int64: 32, Valid: true}) {
		t.Fatalf("a new invoice: %+v", p)
	}
	// The days left fall as time goes, to fewer than the stale invoice priced: refused once, it
	// stays refused for the admin's refund, through the reconcile pass and a report repeated.
	e.now = e.now.Add(26 * 24 * time.Hour)
	e.s.Reconcile(ctx)
	if err := e.s.StarsPaid(ctx, 555, stale.Payload, "ch-stale", "XTR", stale.Amount); !errors.Is(err, ErrRecorded) {
		t.Fatalf("the payment reported again: %v", err)
	}
	if p := e.payment(stale.ID); p.Status != PaymentPaid || p.Error != "device_term_extended" {
		t.Fatalf("6 days left, it no longer waits for the admin: %s %q", p.Status, p.Error)
	}
	if got, _ := e.st.Q.GetUser(ctx, u.ID); got.ExtraDevices != 1 {
		t.Fatalf("6 days left, it gave its device: %d bought", got.ExtraDevices)
	}
}

// The days a by-day invoice priced hold a day more, as a term that waits for its first
// connection moves its end on, never by a whole day; past that, or with the end taken away,
// the device would be had for less. One priced as one price is never outgrown.
func TestDeviceOutgrown(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const day = 24 * 3600
	priced := func(days int64) db.Payment {
		return db.Payment{TermDays: sql.NullInt64{Int64: days, Valid: days >= 0}}
	}
	ends := func(left int64) db.User {
		return db.User{ExpiresAt: sql.NullInt64{Int64: now.Unix() + left, Valid: true}}
	}
	for _, c := range []struct {
		why  string
		pay  db.Payment
		u    db.User
		want bool
	}{
		{"as it was priced", priced(17), ends(17 * day), false},
		{"the time gone since", priced(17), ends(16*day + 3600), false},
		{"a day more", priced(17), ends(18 * day), false},
		{"past a day more", priced(17), ends(18*day + 1), true},
		{"a renewal", priced(17), ends(47 * day), true},
		{"no end any more", priced(17), db.User{}, true},
		{"the 7 days at least", priced(7), ends(8 * day), false},
		{"a renewal of the last days", priced(7), ends(32 * day), true},
		{"one price", priced(-1), ends(400 * day), false},
		{"one price, no end", priced(-1), db.User{}, false},
	} {
		if got := deviceOutgrown(c.pay, c.u, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.why, got, c.want)
		}
	}
}
