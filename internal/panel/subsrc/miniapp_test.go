package subsrc

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
)

// What the buyer can act on is told as it is; a provider that fails or a database that is
// busy is not "payment is off", and a cause nobody has logged yet is flagged for the log.
func TestInvoiceFailure(t *testing.T) {
	for _, c := range []struct {
		err         error
		status      int
		code        string
		unexplained bool
	}{
		{billing.ErrNotForSale, http.StatusConflict, "not_for_sale", false},
		{fmt.Errorf("wrapped: %w", billing.ErrTooMany), http.StatusConflict, "too_many_invoices", false},
		{billing.ErrNotYours, http.StatusConflict, "not_yours", false},
		{billing.ErrProviderOff, http.StatusConflict, "provider_off", false},
		{promo.ErrRefundUnsupported, http.StatusConflict, "promo_method", false},
		{promo.ErrAlreadyApplied, http.StatusConflict, "promo_unavailable", false},
		{fmt.Errorf("invoice: %w", promo.ErrReservationExpired), http.StatusConflict, "promo_unavailable", false},
		{fmt.Errorf("%w: yookassa_unreachable", billing.ErrProviderOff), http.StatusBadGateway, "invoice_failed", false}, // billing logged it
		{errors.New("database is locked"), http.StatusBadGateway, "invoice_failed", true},
	} {
		status, code, unexplained := invoiceFailure(c.err)
		if status != c.status || code != c.code || unexplained != c.unexplained {
			t.Errorf("%v: %d %s %v, want %d %s %v", c.err, status, code, unexplained, c.status, c.code, c.unexplained)
		}
	}
}

func TestPromoUnavailableDoesNotRevealCodeExistence(t *testing.T) {
	for _, err := range []error{promo.ErrNotFound, promo.ErrInactive, promo.ErrExpired, promo.ErrLimit, promo.ErrUserLimit, promo.ErrTariff} {
		if got := promoAttemptCode(err); got != "promo_unavailable" {
			t.Errorf("%v leaked as %q", err, got)
		}
	}
}

func TestPromoAttemptErrorsDoNotRevealEligibility(t *testing.T) {
	for _, err := range []error{promo.ErrNotFound, promo.ErrInactive, promo.ErrExpired, promo.ErrLimit, promo.ErrUserLimit,
		promo.ErrTariff, promo.ErrMinimum, promo.ErrNewUser, promo.ErrFirstPurchase, promo.ErrCurrency, promo.ErrNotDiscount} {
		if got := promoAttemptCode(err); got != "promo_unavailable" {
			t.Errorf("%v leaked as %q", err, got)
		}
	}
}

// A discount is paid only in a way that can refund (promo-codes.mdx): one that cannot is told
// as such, so the buyer picks another. It is checked before the code and says nothing of it.
func TestPromoMethodIsTold(t *testing.T) {
	for _, err := range []error{promo.ErrRefundUnsupported, fmt.Errorf("invoice: %w", promo.ErrRefundUnsupported)} {
		if got := promoAttemptCode(err); got != "promo_method" {
			t.Errorf("%v answered as %q", err, got)
		}
	}
}

func TestPromoAttemptInternalErrorIsNotHidden(t *testing.T) {
	if got := promoAttemptCode(errors.New("database is down")); got != "" {
		t.Errorf("an internal error answered as %q", got)
	}
	if got := promoAttemptCode(fmt.Errorf("redeem: %w", promo.ErrNotBonus)); got != "promo_unavailable" {
		t.Errorf("a wrapped promo error answered as %q", got)
	}
}

func TestPromoErrorsAreGenericAtCheckout(t *testing.T) {
	for _, err := range []error{promo.ErrNotFound, promo.ErrTariff, promo.ErrMinimum, promo.ErrCurrency} {
		if !promoError(err) || promoAttemptCode(err) != "promo_unavailable" {
			t.Errorf("%v is not handled as a generic promo error", err)
		}
	}
	if promoError(billing.ErrProviderOff) {
		t.Fatal("provider error was classified as a promo error")
	}
}

// miniTelegram signs every Mini App request in as account 556, the owner of users.
type miniTelegram struct{ users []db.User }

func (miniTelegram) LinkURL(context.Context, int64) string { return "" }

func (m miniTelegram) MiniAppUser(context.Context, string) (int64, []db.User, error) {
	return 556, m.users, nil
}

// promoFixture is a panel with the discount code WELCOME15 and the subscription pages: the
// panel's own and those of groups (subIn).
type promoFixture struct {
	t   *testing.T
	st  *store.Store
	cfg Config
	n   int              // the subscriptions made
	bot billing.Telegram // the shop's bot; with one that is on, the shop takes Stars
}

func newPromoFixture(t *testing.T) *promoFixture {
	t.Helper()
	st := openStore(t)
	_, err := st.Q.CreatePromoCode(context.Background(), db.CreatePromoCodeParams{Code: "WELCOME15", Type: "percent", Value: 15, Currency: "RUB",
		PerUserLimit: 1, TariffIds: "[]", Enabled: 1, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	return &promoFixture{t: t, st: st, cfg: Config{Appearance: map[int64]domain.GroupAppearance{}}}
}

// blockPage is the default subscription page with its block of type typ shown or hidden.
func blockPage(typ string, on bool) subpage.Page {
	p := subpage.Default()
	for i := range p.Blocks {
		if p.Blocks[i].Type == typ {
			p.Blocks[i].On = on
		}
	}
	return p
}

// panelPromo shows the promo block on the panel's page, or hides it.
func (f *promoFixture) panelPromo(on bool) { f.panelBlock("promo", on) }

// panelBlock shows the block of type typ on the panel's page, or hides it.
func (f *promoFixture) panelBlock(typ string, on bool) {
	f.t.Helper()
	if err := settings.Set(context.Background(), settings.New(f.st.Q), settings.KeySubPage, blockPage(typ, on)); err != nil {
		f.t.Fatal(err)
	}
}

// subIn is a new subscription in a group of its own, whose own page shows the promo block or
// hides it.
func (f *promoFixture) subIn(promoOn bool) db.User { return f.subWith("promo", promoOn) }

// subWith is a new subscription in a group of its own, whose own page shows its block of type
// typ or hides it.
func (f *promoFixture) subWith(typ string, on bool) db.User {
	f.t.Helper()
	ctx := context.Background()
	f.n++
	g, err := f.st.Q.CreateGroup(ctx, db.CreateGroupParams{Name: fmt.Sprint("g", f.n), Color: "gray", CreatedAt: 1})
	if err != nil {
		f.t.Fatal(err)
	}
	raw, err := json.Marshal(blockPage(typ, on))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := domain.SetGroupPage(ctx, f.st.Q, g.ID, string(raw)); err != nil {
		f.t.Fatal(err)
	}
	u := newUser(f.t, f.st, f.n)
	if err := f.st.Q.SetUserGroup(ctx, db.SetUserGroupParams{UserID: u.ID, GroupID: g.ID}); err != nil {
		f.t.Fatal(err)
	}
	f.cfg.Appearance[g.ID] = domain.GroupAppearance{Page: true}
	return u
}

// app is the Mini App with the shop and the promo codes for an account that owns users; with
// pages false it has none of the admin's pages.
func (f *promoFixture) app(pages bool, users ...db.User) *Handler {
	f.t.Helper()
	now := func() time.Time { return time.Unix(1_800_000_000, 0) }
	cfg := f.cfg
	h := NewHandler(f.st, func(context.Context) (Config, error) { return cfg, nil }, nil, now, nil, false)
	h.SetTelegram(miniTelegram{users: users})
	promos := promo.New(f.st, now)
	h.SetPromo(promos)
	shop := billing.New(billing.Deps{Store: f.st, Settings: settings.New(f.st.Q), Promo: promos, Log: slog.New(slog.DiscardHandler), Now: now})
	if f.bot != nil {
		shop.SetTelegram(f.bot)
	}
	h.SetShop(shop)
	if pages {
		h.SetPages(subpage.NewService(f.st.Q))
	}
	return h
}

// askMini posts body to /tg/<path> as the Mini App does: the status and the code it is answered.
func askMini(t *testing.T, h *Handler, path string, body map[string]any) (int, string) {
	t.Helper()
	body["init_data"] = "signed"
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/tg/"+path, bytes.NewReader(raw))
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out.Code
}

// takesPromo checks the answers of h to the requests that take a promo code, for the
// subscription of token ("" none). Taken, they get past the promo block: the code (200, kept
// for the checkout), the history (200), the order, which then fails on its tariff (there is no
// tariff 999); refused, each is 409 promo_unavailable.
func takesPromo(t *testing.T, h *Handler, token string, taken bool, why string) {
	t.Helper()
	type answer struct {
		status int
		code   string
	}
	for _, c := range []struct {
		path string
		body map[string]any
		ok   answer
	}{
		{"promo", map[string]any{"token": token, "code": "WELCOME15"}, answer{http.StatusOK, "WELCOME15"}},
		{"promo-history", map[string]any{"token": token}, answer{http.StatusOK, ""}},
		{"pay", map[string]any{"token": token, "tariff_id": 999, "provider": "stars", "promo_code": "WELCOME15"}, answer{http.StatusConflict, "not_for_sale"}},
	} {
		want := answer{http.StatusConflict, "promo_unavailable"}
		if taken {
			want = c.ok
		}
		if status, code := askMini(t, h, c.path, c.body); status != want.status || code != want.code {
			t.Errorf("%s: %s answered %d %q, want %d %q", why, c.path, status, code, want.status, want.code)
		}
	}
}

// Promo codes are taken where the page the subscriber sees shows its promo block (#358). An
// account without a subscription sees the panel's page; a payment without a code is no
// business of the block.
func TestMiniAppPromoFollowsThePanelPageWithoutSubscriptions(t *testing.T) {
	f := newPromoFixture(t)
	h := f.app(true)
	takesPromo(t, h, "", true, "nothing saved: the default page")
	f.panelPromo(false)
	takesPromo(t, h, "", false, "the block hidden")
	if status, code := askMini(t, h, "pay", map[string]any{"tariff_id": 999, "provider": "stars"}); status != http.StatusConflict || code != "not_for_sale" {
		t.Errorf("a payment without a code: %d %q", status, code)
	}
	f.panelPromo(true)
	takesPromo(t, h, "", true, "the block shown")
}

// A subscription's codes follow the page of its group. A request without a token takes them
// only while the page of one of the account's subscriptions shows the block: leaving the token
// out must not get past every page of the account to the panel's.
func TestMiniAppPromoFollowsTheSubscriptionsPages(t *testing.T) {
	f := newPromoFixture(t)
	f.panelPromo(true)
	off, alsoOff, on := f.subIn(false), f.subIn(false), f.subIn(true)
	h := f.app(true, off, alsoOff)
	takesPromo(t, h, off.SubToken, false, "the subscription's page hides the block")
	takesPromo(t, h, "", false, "no token, every page hides the block")
	h = f.app(true, off, alsoOff, on)
	takesPromo(t, h, on.SubToken, true, "the subscription's page shows the block")
	takesPromo(t, h, off.SubToken, false, "another subscription's page shows it")
	takesPromo(t, h, "", true, "no token, a page shows the block")
}

// Without the admin's pages the page is the built-in one, which shows the promo block: the Mini
// App takes codes as it always did, whatever is saved.
func TestMiniAppPromoWithoutPages(t *testing.T) {
	f := newPromoFixture(t)
	f.panelPromo(false)
	off := f.subIn(false)
	takesPromo(t, f.app(false), "", true, "no subscription")
	takesPromo(t, f.app(false, off), off.SubToken, true, "a subscription")
}

// A page whose settings do not read shows as the default one (publicOf), promo block and all:
// the codes are taken, as the page offers them.
func TestMiniAppPromoOnAPageThatDoesNotRead(t *testing.T) {
	f := newPromoFixture(t)
	if err := f.st.Q.SetSetting(context.Background(), db.SetSettingParams{Key: settings.KeySubPage, Value: "{"}); err != nil {
		t.Fatal(err)
	}
	takesPromo(t, f.app(true), "", true, "an unreadable page")
}

// sells checks the answers of h to the purchases for the subscription of token ("" none; the
// trial and the free plan only then). Open, they get past the shop block to billing, which
// refuses each on its own (there is no tariff 999, no trial, no free plan); closed, each is 409
// shop_closed. The catalog answers either way: it is no purchase.
func sells(t *testing.T, h *Handler, token string, open bool, why string) {
	t.Helper()
	type purchase struct {
		path string
		body map[string]any
		code string // billing's own refusal, past the shop block
	}
	cases := []purchase{{"pay", map[string]any{"token": token, "tariff_id": 999, "provider": "stars"}, "not_for_sale"}}
	if token == "" {
		cases = append(cases, purchase{"pay", map[string]any{"trial": true, "provider": "stars"}, "trial_off"}, purchase{"free", map[string]any{}, "free_off"})
	}
	for _, c := range cases {
		want := c.code
		if !open {
			want = "shop_closed"
		}
		if status, code := askMini(t, h, c.path, c.body); status != http.StatusConflict || code != want {
			t.Errorf("%s: %s %v answered %d %q, want 409 %q", why, c.path, c.body, status, code, want)
		}
	}
	if status, _ := askMini(t, h, "shop", map[string]any{"token": token}); status != http.StatusOK {
		t.Errorf("%s: the catalog answered %d", why, status)
	}
}

// The Mini App sells where the page the subscriber sees shows its shop block, as it shows the
// trial, the free plan and the plans: an account without a subscription sees the panel's page.
func TestMiniAppShopFollowsThePanelPageWithoutSubscriptions(t *testing.T) {
	f := newPromoFixture(t)
	h := f.app(true)
	sells(t, h, "", true, "nothing saved: the default page")
	f.panelBlock("shop", false)
	sells(t, h, "", false, "the shop hidden")
	f.panelBlock("shop", true)
	sells(t, h, "", true, "the shop shown")
}

// A subscription's purchases follow the page of its group; the trial, the free plan and a new
// subscription, which name none, are sold while the page of one of the account's subscriptions
// shows the shop. Without the admin's pages the built-in page sells, as it always did.
func TestMiniAppShopFollowsTheSubscriptionsPages(t *testing.T) {
	f := newPromoFixture(t)
	off, on := f.subWith("shop", false), f.subWith("shop", true)
	h := f.app(true, off)
	sells(t, h, off.SubToken, false, "the subscription's page hides the shop")
	sells(t, h, "", false, "no token, every page hides the shop")
	h = f.app(true, off, on)
	sells(t, h, on.SubToken, true, "the subscription's page shows the shop")
	sells(t, h, off.SubToken, false, "another subscription's page shows it")
	sells(t, h, "", true, "no token, a page shows the shop")
	f.panelBlock("shop", false)
	sells(t, f.app(false, off), off.SubToken, true, "no pages, a subscription")
	sells(t, f.app(false), "", true, "no pages, no subscription")
}

// The token of a request is checked as everywhere, the history's too, and before the promo
// block: a subscription of another account is refused as such, whether its page takes codes
// or not.
func TestMiniAppPromoRefusesAnotherAccountsToken(t *testing.T) {
	f := newPromoFixture(t)
	mine := f.subIn(true)
	for _, theirs := range []db.User{f.subIn(true), f.subIn(false)} {
		for _, c := range []struct {
			path string
			body map[string]any
		}{
			{"promo", map[string]any{"token": theirs.SubToken, "code": "WELCOME15"}},
			{"promo-history", map[string]any{"token": theirs.SubToken}},
			{"pay", map[string]any{"token": theirs.SubToken, "tariff_id": 999, "provider": "stars", "promo_code": "WELCOME15"}},
		} {
			if status, code := askMini(t, f.app(true, mine), c.path, c.body); status != http.StatusForbidden || code != "not_yours" {
				t.Errorf("%s with another account's token: %d %q", c.path, status, code)
			}
		}
	}
}

// botOn is a shop's bot that is on, so the shop takes Stars; it is asked nothing else.
type botOn struct{ billing.Telegram }

func (botOn) BotURL(context.Context) string { return "https://t.me/shop_bot" }

// A discount code is checked against the price the shop shows and the invoice charges: a
// renewal of the subscription with the devices bought that stay with it.
func TestMiniAppPromoPricesTheRenewal(t *testing.T) {
	f := newPromoFixture(t)
	f.bot = botOn{}
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	price := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	if err := domain.Seed(ctx, f.st, now); err != nil {
		t.Fatal(err)
	}
	ts, err := f.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	std := ts[1]
	sale, err := f.st.Q.UpdateTariff(ctx, db.UpdateTariffParams{Name: std.Name, TrafficLimit: std.TrafficLimit, DurationDays: 30, DeviceLimit: std.DeviceLimit,
		ResetStrategy: std.ResetStrategy, Sort: std.Sort, PriceStars: price(150), OnSale: 1, ID: std.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.Q.SetTariffExtraDevices(ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: price(40), DeviceExtraMax: 2, ID: sale.ID}); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(ctx, settings.New(f.st.Q), billing.KeyConfig, billing.Config{Enabled: true, Stars: true, ExtraDevicesKeep: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Q.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "STARS10", Type: "percent", Value: 10, Currency: "XTR",
		PerUserLimit: 1, TariffIds: "[]", Enabled: 1, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	u := newUser(t, f.st, 1)
	if _, err := f.st.DB.ExecContext(ctx, "UPDATE users SET tariff_id = $1, extra_devices = 1, device_limit = 4, expires_at = $2 WHERE id = $3",
		sale.ID, now.Add(30*24*time.Hour).Unix(), u.ID); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"init_data": "signed", "token": u.SubToken, "code": "STARS10", "validate_only": true, "tariff_id": sale.ID, "provider": "stars"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/tg/promo", bytes.NewReader(raw))
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	f.app(false, u).ServeHTTP(w, r)
	var got struct {
		Discount int64  `json:"discount"`
		Final    int64  `json:"final_amount"`
		Currency string `json:"currency"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// 150 ★ for the term and 40 ★ for the device kept: 10% off 190 ★.
	if got.Discount != 19 || got.Final != 171 || got.Currency != "XTR" {
		t.Fatalf("the code on the renewal: %+v, want 19 off, 171 ★", got)
	}
}
