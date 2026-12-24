package account_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/subsrc"
	"mikan/internal/sub/serve"
)

// invoice opens the invoice of offer o by method, as an operation of the addon API does.
func (w *world) invoice(o account.Offer, method string) (db.Payment, error) {
	w.t.Helper()
	provider := method
	if method == kassa {
		provider = billing.AddonPrefix + method
	}
	ref, err := account.ParseOffer(o.ID)
	must(w.t, err)
	switch ref.Kind {
	case billing.KindPackage:
		return w.billing.PackageInvoice(w.ctx, billing.PackageRequest{TgID: buyer, UserID: o.User, PackageID: ref.PackageID, Provider: provider})
	case billing.KindDevice:
		return w.billing.DeviceInvoice(w.ctx, billing.DeviceRequest{TgID: buyer, UserID: o.User, Provider: provider})
	}
	return w.billing.Invoice(w.ctx, billing.InvoiceRequest{TgID: buyer, UserID: o.User, TariffID: ref.TariffID, TermDays: &ref.TermDays, Provider: provider})
}

// The price offered by each way to pay is the one its invoice asks: with the devices bought on top
// that a renewal keeps, in the balance's own currency too.
func TestOfferPriceIsTheInvoices(t *testing.T) {
	w := newWorld(t)
	u := w.subscription(buyer, w.plan)
	if _, err := w.st.Q.AddUserExtraDevice(w.ctx, db.AddUserExtraDeviceParams{UpdatedAt: 1, ID: u.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB.ExecContext(w.ctx, `INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 10000000, 1)`, buyer); err != nil {
		t.Fatal(err)
	}
	offers := w.offers(buyer, 0, billing.KindRenew, billing.KindNew, billing.KindPackage, billing.KindDevice)
	kinds, methods := map[string]int{}, map[string]int{}
	for _, o := range offers {
		kinds[o.Kind]++
		for _, p := range o.Prices {
			methods[p.Method]++
			// Past the panel's limit of invoices an hour; and what the balance paid for is there at once.
			w.now = w.now.Add(10 * time.Minute)
			_, err := w.st.DB.ExecContext(w.ctx, `UPDATE users SET tariff_id = $2, extra_devices = 1, device_limit = 4 WHERE id = $1`, u.ID, w.plan.ID)
			must(t, err)
			pay, err := w.invoice(o, p.Method)
			if err != nil {
				t.Errorf("%s %s by %s: %v", o.Kind, o.ID, p.Method, err)
				continue
			}
			if pay.Amount != p.Amount.Minor || pay.Currency != p.Amount.Currency {
				t.Errorf("%s %s by %s: offered %+v, the invoice asks %d %s", o.Kind, o.ID, p.Method, p.Amount, pay.Amount, pay.Currency)
			}
		}
		// The kept device is in the renewal of its own plan.
		if o.Kind == billing.KindRenew && o.TariffID == w.plan.ID && *o.TermDays == 30 && o.Prices[0].Amount.Minor != 190 {
			t.Errorf("the renewal with a bought device costs %+v", o.Prices[0])
		}
	}
	if kinds[billing.KindRenew] != 3 || kinds[billing.KindNew] != 3 || kinds[billing.KindPackage] != 1 || kinds[billing.KindDevice] != 1 {
		t.Errorf("offers by kind: %v", kinds)
	}
	if methods[billing.Stars] == 0 || methods[kassa] == 0 || methods[billing.Balance] == 0 {
		t.Errorf("ways to pay: %v", methods)
	}
}

// miniApp is Telegram vouching for the buyer in the Mini App.
type miniApp struct{ users []db.User }

func (miniApp) LinkURL(context.Context, int64) string { return "" }

func (m miniApp) MiniAppUser(context.Context, string) (int64, []db.User, error) {
	return buyer, m.users, nil
}

// The offers are those of the Mini App's shop on the same panel, with the same words and prices.
func TestOffersAreTheMiniApps(t *testing.T) {
	w := newWorld(t)
	u := w.subscription(buyer, w.plan)
	h := subsrc.NewHandler(w.st, func(context.Context) (subsrc.Config, error) {
		return subsrc.Config{Config: serve.Config{Lang: "ru"}}, nil
	}, nil, w.clock, nil, false)
	h.SetShop(w.billing)
	h.SetTelegram(miniApp{users: []db.User{u}})
	r := httptest.NewRequest(http.MethodPost, "/tg/shop", strings.NewReader(`{"init_data":"x","token":"`+u.SubToken+`"}`))
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	type item struct {
		ID          int64  `json:"id"`
		Days        int64  `json:"days"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Stars       int64  `json:"stars"`
		Rub         int64  `json:"rub"`
		Terms       []item `json:"terms"`
	}
	var shop struct {
		Offers   []item `json:"offers"`
		Packages []item `json:"packages"`
		Device   *item  `json:"device"`
		Free     *item  `json:"free"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &shop); err != nil || rec.Code != http.StatusOK || shop.Device == nil {
		t.Fatalf("the shop: %d %s %v", rec.Code, rec.Body, err)
	}
	line := func(id, title, summary string, stars, rub int64) string {
		return strings.Join([]string{id, title, summary, strconv.FormatInt(stars, 10), strconv.FormatInt(rub, 10)}, " | ")
	}
	var want []string
	for _, o := range shop.Offers {
		for _, term := range o.Terms {
			want = append(want, line(billing.OfferID(billing.KindNew, o.ID, term.Days, 0), o.Name, term.Description, term.Stars, term.Rub))
		}
	}
	for _, p := range shop.Packages {
		want = append(want, line(billing.OfferID(billing.KindPackage, 0, 0, p.ID), p.Name, p.Description, p.Stars, p.Rub))
	}
	want = append(want, line("d", shop.Device.Name, shop.Device.Description, shop.Device.Stars, shop.Device.Rub))
	if shop.Free != nil {
		want = append(want, line("free", shop.Free.Name, shop.Free.Description, 0, 0))
	}
	var got []string
	for _, o := range w.offers(buyer, 0, billing.KindNew, billing.KindPackage, billing.KindDevice, billing.KindFree) {
		var stars, rub int64
		for _, p := range o.Prices {
			switch p.Method {
			case billing.Stars:
				stars = p.Amount.Minor
			case kassa:
				rub = p.Amount.Minor
			}
		}
		got = append(got, line(o.ID, o.Title, o.Summary, stars, rub))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the offers:\n%s\nthe Mini App:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// What the account may not buy now is not offered.
func TestNothingIsOfferedPastTheRules(t *testing.T) {
	w := newWorld(t)
	if got := w.offers(buyer, 0, model.KindTrial, billing.KindFree); len(got) != 2 || len(got[0].Prices) != 0 || len(got[1].Prices) != 0 {
		t.Fatalf("someone new: %+v", got)
	}
	w.configure(func(c *billing.Config) { c.TrialRub = 100 })
	if got := w.offers(buyer, 0, model.KindTrial); len(got) != 1 || len(got[0].Prices) != 2 {
		t.Errorf("the trial with a price: %+v", got)
	}
	u := w.subscription(buyer, w.plan)
	if got := w.offers(buyer, 0, model.KindTrial); len(got) != 0 {
		t.Errorf("a client is offered the trial: %+v", got)
	}
	// An account the admin tests it with takes it again, and hears of it without asking.
	hasTrial := func() bool {
		return slices.ContainsFunc(w.offers(buyer, 0), func(o account.Offer) bool { return o.Kind == model.KindTrial })
	}
	if hasTrial() {
		t.Error("a client is offered the trial among the tariffs")
	}
	w.configure(func(c *billing.Config) { c.TrialTestTGIDs = []int64{buyer} })
	if !hasTrial() {
		t.Error("a test account is not offered the trial")
	}
	w.configure(func(c *billing.Config) { c.TrialTestTGIDs = nil })
	if _, err := w.st.Q.ArchiveTariff(w.ctx, w.other.ID); err != nil {
		t.Fatal(err)
	}
	w.configure(func(c *billing.Config) { c.AllowNew = false })
	for _, o := range w.offers(buyer, 0) {
		if o.Kind != billing.KindRenew || o.TariffID != w.plan.ID {
			t.Errorf("new buyers are not let in and the other plan is archived, and it is offered: %+v", o)
		}
	}
	for range 2 {
		if _, err := w.st.Q.AddUserExtraDevice(w.ctx, db.AddUserExtraDeviceParams{UpdatedAt: 1, ID: u.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.offers(buyer, u.ID, billing.KindDevice); len(got) != 0 {
		t.Errorf("a device past the most the plan sells: %+v", got)
	}
	w.configure(func(c *billing.Config) { c.Enabled = false })
	if got := w.offers(buyer, 0, billing.KindRenew, billing.KindPackage); len(got) != 0 {
		t.Errorf("sales are off: %+v", got)
	}
}

// An account with as many subscriptions as it may have renews them and buys no other.
func TestFullAccountBuysNoNewSubscription(t *testing.T) {
	w := newWorld(t)
	for range model.MaxLinks {
		w.subscription(buyer, w.other)
	}
	for _, o := range w.offers(buyer, 0) {
		if o.Kind != billing.KindRenew || o.ChangesTariff != (o.TariffID != w.other.ID) {
			t.Errorf("offered: %+v", o)
		}
	}
}

// A subscription of another account is as one that does not exist.
func TestOffersForAnothersSubscription(t *testing.T) {
	w := newWorld(t)
	mine, theirs := w.subscription(buyer, w.plan), w.subscription(stranger, w.plan)
	for _, id := range []int64{theirs.ID, 1 << 40} {
		if _, err := w.s.Offers(w.ctx, buyer, id, []string{billing.KindPackage}); !errors.Is(err, account.ErrNotFound) {
			t.Errorf("subscription %d: %v", id, err)
		}
	}
	for _, o := range w.offers(buyer, mine.ID) {
		if o.User != mine.ID {
			t.Errorf("narrowed to one subscription: %+v", o)
		}
	}
}

func TestShop(t *testing.T) {
	w := newWorld(t)
	got, err := json.Marshal(w.s.Shop(w.ctx))
	must(t, err)
	plan, other := strconv.FormatInt(w.plan.ID, 10), strconv.FormatInt(w.other.ID, 10)
	want := `{"selling":true,"new_subscriptions":true,"methods":[{"method":"stars","title":"Telegram Stars"},{"method":"kassa","title":"Касса"},{"method":"balance","title":"С баланса"}],` +
		`"trial":{"tariff_id":` + plan + `,"paid":false},"free_plan":{"tariff_id":` + other + `,"needs_channel":true}}`
	if string(got) != want {
		t.Errorf("the shop %s, want %s", got, want)
	}
}

// Reading the offers takes as many queries for fifty plans as for two.
func TestOffersReadInConstantQueries(t *testing.T) {
	w := newWorld(t)
	w.subscription(buyer, w.plan)
	traced, trace, err := storetest.WithTrace(w.ctx, w.st)
	must(t, err)
	t.Cleanup(func() { traced.Close() })
	w.billing = billing.New(billing.Deps{Store: traced, Settings: w.set, Users: w.users, Now: w.clock, MaxLinks: model.MaxLinks})
	w.billing.SetTelegram(starsBot{})
	s := w.service(traced)
	count := func() (offers, queries int) {
		t.Helper()
		out, err := s.Offers(w.ctx, buyer, 0, []string{billing.KindRenew, billing.KindNew, billing.KindPackage, billing.KindDevice})
		must(t, err)
		_, outside := trace.Take()
		return len(out), len(outside)
	}
	few, before := count()
	for i := range 50 {
		_, err := w.st.DB.ExecContext(w.ctx, `INSERT INTO tariffs (name, duration_days, price_stars, on_sale, created_at) VALUES ($1, 30, 10, 1, 1)`, "plan "+strconv.Itoa(i))
		must(t, err)
	}
	many, after := count()
	if many != few+100 || before == 0 || after != before {
		t.Errorf("%d offers in %d queries, then %d in %d", few, before, many, after)
	}
}

// The payment addons are read at once, and once for all the subscriptions.
func TestOffersReadThePaymentAddonsOnce(t *testing.T) {
	w := newWorld(t)
	for range model.MaxLinks {
		w.subscription(buyer, w.plan)
	}
	traced, trace, err := storetest.WithTrace(w.ctx, w.st)
	must(t, err)
	t.Cleanup(func() { traced.Close() })
	v3 := w.adaptersV3()
	all := v3.methods
	w.billing = billing.New(billing.Deps{Store: traced, Settings: w.set, Users: w.users, Now: w.clock, MaxLinks: model.MaxLinks, Methods: v3})
	s := w.service(traced)
	for _, kind := range []string{billing.KindRenew, billing.KindPackage, billing.KindDevice} {
		// billing reads what is on sale for each subscription; the names are read once more.
		reads := 2
		if kind != billing.KindRenew {
			reads = model.MaxLinks + 1
		}
		count := func(methods int) int {
			t.Helper()
			v3.methods = all[:methods]
			out, err := s.Offers(w.ctx, buyer, 0, []string{kind})
			must(t, err)
			if len(out) == 0 || len(out[0].Prices) != methods+1 || out[0].Prices[0].Title != "Касса "+all[0].IID {
				t.Fatalf("%s: %+v", kind, out)
			}
			_, queries := trace.Take()
			if n := v3.takeReads(); n != reads {
				t.Errorf("%s: the addons were read %d times, want %d", kind, n, reads)
			}
			return len(queries)
		}
		if one, many := count(1), count(len(all)); one != many {
			t.Errorf("%s: %d queries with one payment addon, %d with %d", kind, one, many, len(all))
		}
	}
}

func TestParseOffer(t *testing.T) {
	for id, want := range map[string]account.OfferRef{
		"t_3_30": {Kind: billing.KindNew, TariffID: 3, TermDays: 30},
		"t_3_0":  {Kind: billing.KindNew, TariffID: 3},
		"p_9":    {Kind: billing.KindPackage, PackageID: 9},
		"d":      {Kind: billing.KindDevice},
		"trial":  {Kind: model.KindTrial},
		"free":   {Kind: billing.KindFree},
	} {
		if got, err := account.ParseOffer(id); err != nil || got != want {
			t.Errorf("%s: %+v %v", id, got, err)
		}
	}
	for _, id := range []string{"", "t", "t_3", "t_3_30:DROP", "t_-1_30", "t_3_-1", "t_0_30", "t_03_30", "t_+3_30", "t_3_30_1", "t_99999999999999999999_1",
		"p_", "p_0", "p_x", "d_1", "device", "new", "renew", "package", "topup", "trial_1", "T_3_30", " d"} {
		if got, err := account.ParseOffer(id); !errors.Is(err, account.ErrNotFound) {
			t.Errorf("%q: %+v %v", id, got, err)
		}
	}
}

// The Mini App takes the codes of an account by the page its subscriptions see, the panel's own while
// it has none.
func TestPromoCodes(t *testing.T) {
	w := newWorld(t)
	on, err := w.s.PromoCodes(w.ctx, buyer)
	must(t, err)
	if !on {
		t.Error("the panel's page as built takes promo codes")
	}
	page := subpage.Default()
	for i := range page.Blocks {
		page.Blocks[i].On = page.Blocks[i].Type != "promo"
	}
	must(t, settings.Set(w.ctx, w.set, settings.KeySubPage, page))
	if on, err = w.s.PromoCodes(w.ctx, buyer); err != nil || on {
		t.Errorf("the page hides the promo codes: %v %v", on, err)
	}
}
