package account_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/subpage"
)

const (
	buyer    = 555
	stranger = 556
	kassa    = "kassa" // the payment addon
)

type noChanges struct{}

func (noChanges) PoliciesChanged() {}
func (noChanges) SlotsChanged()    {}

// starsBot is the bot that takes Stars; it has a channel.
type starsBot struct{}

func (starsBot) InvoiceLink(context.Context, string, string, string, int64) (string, error) {
	return "https://t.me/$invoice", nil
}
func (starsBot) RefundStars(context.Context, int64, string) error { return nil }
func (starsBot) BotURL(context.Context) string                    { return "https://t.me/mikan_test_bot" }
func (starsBot) Channel(context.Context) (string, bool)           { return "https://t.me/acme_news", true }
func (starsBot) Subscribed(context.Context, int64) (bool, error)  { return true, nil }

// world is a panel that sells by Stars, by a payment addon and from a balance in dollars: a plan of
// two terms with places for devices, another plan and a package.
type world struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	set     *settings.Settings
	users   *domain.Users
	billing *billing.Service
	s       *account.Service
	now     time.Time
	cfg     billing.Config
	plan    db.Tariff
	other   db.Tariff
	pack    db.TrafficPackage
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	must(t, err)
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, ctx: ctx, st: st, now: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)}
	must(t, domain.Seed(w.ctx, st, w.now))
	w.set = settings.New(st.Q)
	w.users = domain.NewUsers(st, domain.NewPool(st, w.clock), noChanges{}, w.clock)
	log := slog.New(slog.DiscardHandler)
	w.billing = billing.New(billing.Deps{Store: st, Settings: w.set, Users: w.users, Log: log, Now: w.clock, MaxLinks: model.MaxLinks,
		Addons: addons.New(runKassa(t), "", "0.5.0", log, w.clock)})
	w.billing.SetTelegram(starsBot{})
	_, err = w.billing.SetAddonConfig(w.ctx, kassa, true, addons.Settings{})
	must(t, err)
	w.s = w.service(st)

	tariffs, err := st.Q.ListTariffs(w.ctx)
	must(t, err)
	w.plan = w.sell(tariffs[1].ID, "Месяц", 150, 19900)
	w.other = w.sell(tariffs[2].ID, "Другой", 300, 39900)
	must(t, domain.SetTariffTerms(w.ctx, st.Q, w.plan.ID, []domain.Term{{Days: 30, PriceStars: price(150), PriceRub: price(19900)}, {Days: 90, PriceRub: price(49900)}}))
	must(t, st.Q.SetTariffExtraDevices(w.ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: price(40), DevicePriceRub: price(4900), DeviceExtraMax: 2, ID: w.plan.ID}))
	w.pack, err = st.Q.CreateTrafficPackage(w.ctx, db.CreateTrafficPackageParams{Name: "Пакет", Bytes: 50 * model.GiB, Lifetime: model.LifetimeUsed,
		PriceStars: price(70), PriceRub: price(9900), OnSale: 1, CreatedAt: 1})
	must(t, err)
	w.configure(func(c *billing.Config) {
		*c = billing.Config{Enabled: true, Stars: true, AllowNew: true, ExtraDevicesKeep: true, TrialTariffID: w.plan.ID, FreeTariffID: w.other.ID, FreeCondition: billing.FreeChannel,
			Balance: billing.BalanceConfig{Enabled: true, Currency: "USD", Rate: 90, Details: "card"}}
	})
	return w
}

func (w *world) clock() time.Time { return w.now }

func (w *world) service(st *store.Store) *account.Service { return w.serviceOf(st, nil) }

// serviceOf is the service over st with the bot's channel ch; nil: there is no bot.
func (w *world) serviceOf(st *store.Store, ch account.Channel) *account.Service {
	pool := domain.NewPool(st, w.clock)
	return account.New(account.Deps{Store: st, Billing: w.billing, Users: domain.NewUsers(st, pool, noChanges{}, w.clock), Devices: domain.NewDevices(st, pool, noChanges{}, w.clock),
		Pages: subpage.NewService(st.Q), Log: slog.New(slog.DiscardHandler), Now: w.clock, Channel: ch, Rechecks: new(account.Rechecks),
		Lang: func(context.Context) string { return "ru" }})
}

// save writes a setting.
func (w *world) save(key string, value any) {
	w.t.Helper()
	must(w.t, settings.Set(w.ctx, w.set, key, value))
}

func (w *world) configure(change func(*billing.Config)) {
	w.t.Helper()
	change(&w.cfg)
	w.save(billing.KeyConfig, w.cfg)
}

// sell puts the tariff id on sale for a month.
func (w *world) sell(id int64, name string, stars, rub int64) db.Tariff {
	w.t.Helper()
	t, err := w.st.Q.UpdateTariff(w.ctx, db.UpdateTariffParams{Name: name, TrafficLimit: sql.NullInt64{Int64: 100 * model.GiB, Valid: true}, DurationDays: 30,
		DeviceLimit: price(3), ResetStrategy: "none", PriceStars: price(stars), PriceRub: price(rub), OnSale: 1, ID: id})
	must(w.t, err)
	return t
}

// subscription is a subscription of tgID on tariff.
func (w *world) subscription(tgID int64, tariff db.Tariff) db.User {
	w.t.Helper()
	u, err := w.users.Create(w.ctx, domain.CreateInput{Name: "Телефон", TariffID: tariff.ID})
	must(w.t, err)
	must(w.t, w.st.Q.LinkTg(w.ctx, db.LinkTgParams{UserID: u.ID, TgID: tgID, CreatedAt: 1}))
	return u
}

func (w *world) offers(tgID, userID int64, kinds ...string) []account.Offer {
	w.t.Helper()
	out, err := w.s.Offers(w.ctx, tgID, userID, kinds)
	must(w.t, err)
	return out
}

// invoicing is the rest of billing.Methods, which nobody here calls.
type invoicing = interface {
	Method(ctx context.Context, iid string) (v3pay.Method, bool, error)
	Invoice(ctx context.Context, iid string, r v3pay.InvoiceRequest) (v3pay.Invoice, error)
	Status(ctx context.Context, iid, externalID string) (v3pay.Status, error)
	Webhook(ctx context.Context, iid string, n v3pay.Notification) (string, error)
	Refund(ctx context.Context, iid string, r v3pay.RefundRequest) error
}

// adaptersV3 are payment addons of protocol v3 that take rubles, with how many times they were read.
type adaptersV3 struct {
	invoicing
	methods []v3pay.Method
	reads   int
}

func (a *adaptersV3) Methods(context.Context) ([]v3pay.Method, error) {
	a.reads++
	return a.methods, nil
}

// takeReads is how many times they were read since the last takeReads.
func (a *adaptersV3) takeReads() int {
	n := a.reads
	a.reads = 0
	return n
}

// adaptersV3 installs some payment addons.
func (w *world) adaptersV3() *adaptersV3 {
	w.t.Helper()
	a := &adaptersV3{}
	for _, iid := range []string{"cardlink", "cryptobot", "platega", "yookassa"} {
		v3paytest.Install(w.t, w.st, iid)
		a.methods = append(a.methods, v3pay.Method{IID: iid, Name: map[string]string{"ru": "Касса " + iid}, Currencies: []string{"RUB"}, Enabled: true, Live: true})
	}
	return a
}

// runKassa runs a payment addon that takes rubles, and gives the panel's data directory that lists it.
func runKassa(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/info":
			_, _ = io.WriteString(rw, `{"id":"kassa","protocol":1,"version":"1.0.0","name":{"en":"Till","ru":"Касса"},"currencies":["RUB"],"capabilities":["webhook"],"settings":[]}`)
		case "/v1/invoices":
			_, _ = io.WriteString(rw, `{"external_id":"`+time.Now().Format(time.RFC3339Nano)+`","pay_url":"https://pay.example/1"}`)
		default:
			_, _ = io.WriteString(rw, `{}`)
		}
	}))
	t.Cleanup(srv.Close)
	state, err := json.Marshal(addons.State{Adapters: map[string]addons.Installed{kassa: {Version: "1.0.0", Digest: "sha256:1", Status: "running",
		Listen: strings.TrimPrefix(srv.URL, "http://"), Token: "adapter-token"}}})
	must(t, err)
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "addons"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "addons", "state.json"), state, 0o600))
	return dir
}

func price(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
