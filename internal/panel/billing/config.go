package billing

import (
	"context"
	"database/sql"
	"slices"

	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
)

// The sales' settings (Config) and what is on sale through which provider (Available).

// Config is what the admin sets; the adapters' settings are their own (AddonConfig).
type Config struct {
	// Enabled is the switch for selling at all: off, the bot and the Mini App offer
	// nothing and take no new invoices, while invoices already opened are still applied.
	Enabled bool `json:"enabled"`
	Stars   bool `json:"stars"`
	// AllowNew lets people without a subscription buy one; off: only renewals.
	AllowNew bool `json:"allow_new"`
	// Website enables browser sales, separately from the Telegram shop.
	Website bool `json:"website"`
	// RenewResetsTraffic: a paid renewal also starts a new traffic period; off, the
	// counter keeps running and only the term is extended.
	RenewResetsTraffic bool `json:"renew_resets_traffic"`
	// TrialTariffID is the tariff of the free trial a Telegram account may take once in
	// the bot; 0: no trial. It works with selling off too: it takes no payment.
	TrialTariffID int64 `json:"trial_tariff_id,omitempty"`
	// TrialStars and TrialRub (kopecks) put a price on the trial; both 0: it is free. A
	// priced trial is bought in the bot and the Mini App, once per account like the free
	// one, through the providers that take its price: it needs selling on.
	TrialStars int64 `json:"trial_stars,omitempty"`
	TrialRub   int64 `json:"trial_rub,omitempty"`
	// TrialTestTGIDs are admin Telegram account IDs allowed to take the trial repeatedly
	// (without recording in trials) to test the trial tariff and bot texts in Telegram.
	TrialTestTGIDs []int64 `json:"trial_test_tg_ids,omitempty"`
	// FreeTariffID is the tariff of the free plan (free.go): unlike the trial, an account
	// takes it again once its previous free subscription has ended, and the trial's counts
	// as one while it runs; 0: no free plan. It takes no payment, so it works with selling
	// off too.
	FreeTariffID int64 `json:"free_tariff_id,omitempty"`
	// FreeCondition is what the free plan asks of an account: FreeNoCondition, or
	// FreeChannel, a subscription to the bot's channel.
	FreeCondition string `json:"free_condition,omitempty"`
	// ExtraDevicesKeep: devices bought on top of the tariff stay with renewals, which are
	// then priced with them; off, they last until the term ends.
	ExtraDevicesKeep bool `json:"extra_devices_keep,omitempty"`
	// Balance is the accounts' internal balance (balance.go).
	Balance BalanceConfig `json:"balance"`
}

// TrialPaid: the trial has a price and is bought, not taken.
func (c Config) TrialPaid() bool { return c.Model().TrialPaid() }

// IsTrialTester reports whether tgID may take the trial repeatedly for testing.
func (c Config) IsTrialTester(tgID int64) bool { return slices.Contains(c.TrialTestTGIDs, tgID) }

// DefaultConfig: selling off until the admin turns it on; then Stars (it needs nothing but
// the bot) and new buyers are welcome.
var DefaultConfig = Config{Stars: true, AllowNew: true, RenewResetsTraffic: true}

// LoadConfig reads the payment settings. A read error is returned, never replaced by the
// defaults: settings changed on top of those and saved would switch selling off and
// forget the providers.
func (s *Service) LoadConfig(ctx context.Context) (Config, error) {
	return LoadConfig(ctx, s.d.Settings)
}

// LoadConfig is Service.LoadConfig over the given settings: a transaction's, when the
// payment settings are read to be changed.
func LoadConfig(ctx context.Context, set *settings.Settings) (Config, error) {
	// Payment settings saved before the switch existed (0.4.0, 0.4.1) come from panels that
	// set up selling: they keep selling. A panel that never saved them starts with it off.
	saved := DefaultConfig
	saved.Enabled = true
	c, found, err := settings.GetOver(ctx, set, KeyConfig, saved)
	switch {
	case err != nil:
		return DefaultConfig, err
	case !found:
		return DefaultConfig, nil
	}
	return c, nil
}

// Config is what decides what is on offer. When the settings cannot be read nothing is:
// selling fails closed until the store answers again.
func (s *Service) Config(ctx context.Context) Config {
	c, err := s.LoadConfig(ctx)
	if err != nil {
		// A caller that left (a page closed before the answer) failed only its own read: the
		// store is fine and selling goes on for everyone else.
		if ctx.Err() == nil {
			s.d.Log.Warn("billing: payment settings unreadable, selling paused", "err", err)
		}
		c.Enabled = false
	}
	return c
}

// Available says which providers can take a payment right now: selling on, Stars with
// the bot running, and the adapters that are on, set up and running.
type Available struct {
	Stars bool
	// Addons are the adapters that take rubles now, by id.
	Addons []string
	// Balance pays at the ruble prices, in its own currency; zero while it is off.
	Balance BalanceConfig
}

func (a Available) Any() bool { return a.Model().Any() }

// Rub: some provider takes rubles (the balance counts: it pays the ruble prices).
func (a Available) Rub() bool { return a.Model().Rub() }

func (a Available) has(provider string) bool {
	switch provider {
	case Stars:
		return a.Stars
	case Balance:
		return a.Balance.On()
	}
	id := model.AddonID(provider)
	return id != "" && slices.Contains(a.Addons, id)
}

func (s *Service) Available(ctx context.Context) Available {
	c := s.Config(ctx)
	if !c.Enabled {
		return Available{}
	}
	tg := s.telegram()
	av := Available{
		Stars:  c.Stars && tg != nil && tg.BotURL(ctx) != "",
		Addons: s.availableAddons(ctx, true),
	}
	if c.Balance.On() {
		av.Balance = c.Balance
	}
	return av
}

// prices are the prices of an item the available providers take: 0 where none does.
func (av Available) prices(stars, rub sql.NullInt64) (inStars, inRub int64) {
	if av.Stars && stars.Valid {
		inStars = stars.Int64
	}
	if av.Rub() && rub.Valid {
		inRub = rub.Int64
	}
	return inStars, inRub
}

// price is what a buyer pays with provider for an item with these prices: Stars for
// Stars, rubles for the others; ok false when the provider cannot take it now.
func (av Available) price(provider string, stars, rub sql.NullInt64) (amount int64, currency string, ok bool) {
	switch {
	case provider == Stars && av.Stars && stars.Valid:
		return stars.Int64, "XTR", true
	case provider == Balance && av.has(provider) && rub.Valid:
		return av.Balance.FromRub(rub.Int64), av.Balance.Currency, true
	case provider != Stars && av.has(provider) && rub.Valid:
		return rub.Int64, "RUB", true
	}
	return 0, "", false
}
