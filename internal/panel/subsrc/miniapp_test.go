package subsrc

import (
	"bytes"
	"context"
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
		{promo.ErrRefundUnsupported, http.StatusConflict, "promo_unavailable", false},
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

func TestPromoAttemptInternalErrorIsNotHidden(t *testing.T) {
	if got := promoAttemptCode(errors.New("database is down")); got != "" {
		t.Errorf("an internal error answered as %q", got)
	}
	if got := promoAttemptCode(fmt.Errorf("redeem: %w", promo.ErrNotBonus)); got != "promo_unavailable" {
		t.Errorf("a wrapped promo error answered as %q", got)
	}
}

func TestPromoErrorsAreGenericAtCheckout(t *testing.T) {
	for _, err := range []error{promo.ErrNotFound, promo.ErrTariff, promo.ErrMinimum, promo.ErrCurrency, promo.ErrRefundUnsupported} {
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
	n   int // the subscriptions made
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

// promoPage is the default subscription page with its promo block shown or hidden.
func promoPage(on bool) subpage.Page {
	p := subpage.Default()
	for i := range p.Blocks {
		if p.Blocks[i].Type == "promo" {
			p.Blocks[i].On = on
		}
	}
	return p
}

// panelPromo shows the promo block on the panel's page, or hides it.
func (f *promoFixture) panelPromo(on bool) {
	f.t.Helper()
	if err := settings.Set(context.Background(), settings.New(f.st.Q), settings.KeySubPage, promoPage(on)); err != nil {
		f.t.Fatal(err)
	}
}

// subIn is a new subscription in a group of its own, whose own page shows the promo block or
// hides it.
func (f *promoFixture) subIn(promoOn bool) db.User {
	f.t.Helper()
	ctx := context.Background()
	f.n++
	g, err := f.st.Q.CreateGroup(ctx, db.CreateGroupParams{Name: fmt.Sprint("g", f.n), Color: "gray", CreatedAt: 1})
	if err != nil {
		f.t.Fatal(err)
	}
	raw, err := json.Marshal(promoPage(promoOn))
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
	h.SetShop(billing.New(billing.Deps{Store: f.st, Settings: settings.New(f.st.Q), Promo: promos, Log: slog.New(slog.DiscardHandler), Now: now}))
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
