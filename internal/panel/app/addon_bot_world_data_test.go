package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
)

// The panel the screens of the bot are drawn on, as testdata/addons-v3/bot-golden/world.json says it is.
// botpanel/screens_world_test.go puts the same panel under the bot of protocol 2, whose snapshots they are.

const screensDir = "../../../testdata/addons-v3/bot-golden"

type (
	worldFile struct {
		About         string                     `json:"about"`
		Now           time.Time                  `json:"now"`
		SubBase       string                     `json:"sub_base"`
		Settings      map[string]json.RawMessage `json:"settings"`
		Billing       json.RawMessage            `json:"billing"` // over an empty billing.Config
		Bot           json.RawMessage            `json:"bot"`     // over bottext.Default
		Adapters      []worldAdapter             `json:"adapters"`
		Groups        []worldGroup               `json:"groups"`
		Packages      []worldPackage             `json:"packages"`
		Tariffs       []worldTariff              `json:"tariffs"`
		Accounts      map[string]worldAccount    `json:"accounts"`
		Subscriptions []worldSubscription        `json:"subscriptions"`
	}
	worldAdapter struct {
		ID   string            `json:"id"`
		Name map[string]string `json:"name"`
	}
	worldGroup struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	worldPackage struct {
		ID       int64   `json:"id"`
		Name     string  `json:"name"`
		GB       float64 `json:"gb"`
		Group    int64   `json:"group"`
		Lifetime string  `json:"lifetime"`
		Days     int64   `json:"days"`
		Stars    int64   `json:"stars"`
		Rub      int64   `json:"rub"`
	}
	worldTariff struct {
		ID           int64              `json:"id"`
		Name         string             `json:"name"`
		Days         int64              `json:"days"`
		GB           float64            `json:"gb"`
		Devices      int64              `json:"devices"`
		DeviceMode   string             `json:"device_mode"`
		Speed        int64              `json:"speed"`
		Reset        string             `json:"reset"`
		BillingDay   int64              `json:"billing_day"`
		OnSale       bool               `json:"on_sale"`
		Stars        int64              `json:"stars"`
		Rub          int64              `json:"rub"`
		Terms        []worldTerm        `json:"terms"`
		Description  string             `json:"description"`
		Groups       []worldTariffGroup `json:"groups"`
		Gifts        []int64            `json:"gifts"`
		ExtraDevices struct {
			Max   int64 `json:"max"`
			Stars int64 `json:"stars"`
			Rub   int64 `json:"rub"`
		} `json:"extra_devices"`
	}
	worldTerm struct {
		Days  int64 `json:"days"`
		Stars int64 `json:"stars"`
		Rub   int64 `json:"rub"`
	}
	worldTariffGroup struct {
		ID   int64   `json:"id"`
		Mode string  `json:"mode"`
		GB   float64 `json:"gb"`
	}
	worldAccount struct {
		ID        int64  `json:"id"`
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
	}
	worldSubscription struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Account string `json:"account"` // "" for one nobody linked
		Tariff  int64  `json:"tariff"`
		subscriptionState
		Groups []struct {
			ID     int64   `json:"id"`
			UsedGB float64 `json:"used_gb"`
		} `json:"groups"`
		Devices []worldDevice `json:"devices"`
	}
	// subscriptionState is what a step of a scenario changes of a subscription (given), too.
	subscriptionState struct {
		Expires  string  `json:"expires,omitempty"` // from now, a time.Duration
		Forever  bool    `json:"forever,omitempty"`
		UpGB     float64 `json:"up_gb,omitempty"`
		DownGB   float64 `json:"down_gb,omitempty"`
		Disabled bool    `json:"disabled,omitempty"`
	}
	worldDevice struct {
		ID        int64   `json:"id"`
		HWID      string  `json:"hwid"` // "" for the apps that send no id
		Name      string  `json:"name"`
		Model     string  `json:"model"`
		OS        string  `json:"os"`
		OSVersion string  `json:"os_version"`
		App       string  `json:"app"`
		Seen      string  `json:"seen"` // from now, a time.Duration
		UsedGB    float64 `json:"used_gb"`
	}
)

func readWorld(t *testing.T) worldFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(screensDir, "world.json"))
	if err != nil {
		t.Fatal(err)
	}
	var w worldFile
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(&w); err != nil {
		t.Fatalf("world.json: %v", err)
	}
	return w
}

// after is the moment d from now, unix seconds.
func (w *botWorld) after(d string) int64 {
	w.t.Helper()
	dur, err := time.ParseDuration(d)
	w.must(err)
	return w.clock().Add(dur).Unix()
}

func (w *botWorld) link(account string, user int64) {
	w.must(w.st.Q.LinkTg(w.ctx, db.LinkTgParams{UserID: user, TgID: w.account(account).ID, CreatedAt: w.clock().Unix()}))
}

func (w *botWorld) account(name string) worldAccount {
	w.t.Helper()
	a, ok := w.world.Accounts[name]
	if !ok {
		w.t.Fatalf("no account %q in world.json", name)
	}
	return a
}

// settings writes the panel's and the bot's settings, the bot switched on and the subscriptions at sub_base.
func (w *botWorld) settings() {
	base, err := url.Parse(w.world.SubBase)
	w.must(err)
	port, err := strconv.Atoi(base.Port())
	w.must(err)
	values := map[string]any{tgate.KeyEnabled: true, tgate.KeyToken: realBotToken, settings.KeyDefaultLang: w.lang,
		settings.KeyDomain: base.Hostname(), settings.KeyPanelPort: port, settings.KeySubPath: strings.Trim(base.Path, "/")}
	for k, v := range w.world.Settings {
		values[k] = v
	}
	for k, v := range values {
		w.must(settings.Set(w.ctx, w.p.Settings, k, v))
	}
	w.setBilling(nil)
	w.setBot(nil)
}

// setBilling saves the world's sales settings with over on them.
func (w *botWorld) setBilling(over json.RawMessage) {
	var c billing.Config
	w.overlay(&c, w.world.Billing, over)
	w.must(settings.Set(w.ctx, w.p.Settings, billing.KeyConfig, c))
}

// setBot saves the default bot with the world's changes and over on them.
func (w *botWorld) setBot(over json.RawMessage) {
	c := bottext.Default(w.lang)
	w.overlay(&c, w.world.Bot, over)
	w.must(c.Validate())
	w.must(settings.Set(w.ctx, w.p.Settings, tgate.KeyConfig, c))
}

func (w *botWorld) overlay(v any, layers ...json.RawMessage) {
	w.t.Helper()
	for _, l := range layers {
		if len(l) == 0 {
			continue
		}
		d := json.NewDecoder(strings.NewReader(string(l)))
		d.DisallowUnknownFields()
		w.must(d.Decode(v))
	}
}

func gib(n float64) int64 { return int64(n * float64(domain.GiB)) }

// some is a value the panel keeps, 0 for none.
func some(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: n != 0} }

// same fails unless the panel gave what the world says is id the id it says.
func (w *botWorld) same(what string, got, want int64, err error) {
	w.t.Helper()
	if err != nil || got != want {
		w.t.Fatalf("%s has id %d in world.json, the panel gave %d (%v)", what, want, got, err)
	}
}

func (w *botWorld) tariffs() {
	for _, g := range w.world.Groups {
		p, err := w.st.Q.CreateTrafficPool(w.ctx, db.CreateTrafficPoolParams{Name: g.Name, CreatedAt: w.now.Unix()})
		w.same("group "+g.Name, p.ID, g.ID, err)
		_, err = storetest.ServePool(w.ctx, w.st.Q, p.ID)
		w.must(err)
	}
	for i, t := range w.world.Tariffs {
		w.tariff(t, int64(i))
	}
}

func (w *botWorld) tariff(t worldTariff, sort int64) {
	q := w.st.Q
	reset := t.Reset
	if reset == "" {
		reset = "none"
	}
	made, err := q.CreateTariff(w.ctx, db.CreateTariffParams{Name: t.Name, TrafficLimit: some(gib(t.GB)), DurationDays: t.Days, DeviceLimit: some(t.Devices),
		ResetStrategy: reset, Sort: sort, CreatedAt: w.now.Unix(), BillingDay: some(t.BillingDay), PriceStars: some(t.Stars), PriceRub: some(t.Rub),
		OnSale: map[bool]int64{true: 1}[t.OnSale], SpeedLimit: some(t.Speed), Description: t.Description})
	w.same("tariff "+t.Name, made.ID, t.ID, err)
	terms := make([]domain.Term, len(t.Terms))
	for i, term := range t.Terms {
		terms[i] = domain.Term{Days: term.Days, PriceStars: some(term.Stars), PriceRub: some(term.Rub)}
	}
	w.must(domain.SetTariffTerms(w.ctx, q, t.ID, terms))
	if t.DeviceMode != "" {
		w.must(q.SetTariffDeviceMode(w.ctx, db.SetTariffDeviceModeParams{DeviceMode: t.DeviceMode, ID: t.ID}))
	}
	w.must(q.SetTariffExtraDevices(w.ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: some(t.ExtraDevices.Stars), DevicePriceRub: some(t.ExtraDevices.Rub),
		DeviceExtraMax: t.ExtraDevices.Max, ID: t.ID}))
	for _, g := range t.Groups {
		w.must(q.AddTariffPool(w.ctx, db.AddTariffPoolParams{TariffID: t.ID, PoolID: g.ID, Mode: g.Mode, TrafficLimit: some(gib(g.GB))}))
	}
}

// packages come after the tariffs, which name the ones they give.
func (w *botWorld) packages() {
	catalog := domain.NewPackages(w.st, w.clock)
	for i, p := range w.world.Packages {
		made, err := catalog.Create(w.ctx, domain.PackageInput{Name: p.Name, Bytes: gib(p.GB), PoolID: p.Group, Lifetime: p.Lifetime, Days: p.Days,
			PriceStars: some(p.Stars), PriceRub: some(p.Rub), OnSale: true, Sort: int64(i)})
		w.same("package "+p.Name, made.ID, p.ID, err)
	}
	for _, t := range w.world.Tariffs {
		if len(t.Gifts) == 0 {
			continue
		}
		row, err := w.st.Q.GetTariff(w.ctx, t.ID)
		w.must(err)
		w.must(domain.SetTariffGifts(w.ctx, w.st.Q, row, t.Gifts))
	}
}

func (w *botWorld) subscriptions() {
	q := w.st.Q
	for _, a := range w.world.Accounts {
		w.must(q.UpsertTgChat(w.ctx, db.UpsertTgChatParams{TgID: a.ID, Username: a.Username, FirstName: a.FirstName, CreatedAt: w.now.Unix(), UpdatedAt: w.now.Unix()}))
	}
	for _, sub := range w.world.Subscriptions {
		u, err := w.users.Create(w.ctx, domain.CreateInput{Name: sub.Name, TariffID: sub.Tariff})
		w.same("subscription "+sub.Name, u.ID, sub.ID, err)
		w.state(u.ID, sub.subscriptionState)
		if sub.Account != "" {
			w.link(sub.Account, u.ID)
		}
		for _, g := range sub.Groups {
			w.exec("UPDATE user_pools SET used_down = $1 WHERE user_id = $2 AND pool_id = $3", gib(g.UsedGB), u.ID, g.ID)
		}
		for _, d := range sub.Devices {
			w.device(u, d)
		}
	}
}

// state puts a subscription in a state: the term, the traffic and the switch, all of them.
func (w *botWorld) state(id int64, st subscriptionState) {
	expires := sql.NullInt64{}
	if !st.Forever {
		expires = some(w.after(st.Expires))
	}
	status := "active"
	if st.Disabled {
		status = "disabled"
	}
	w.exec("UPDATE users SET expires_at = $1, used_up = $2, used_down = $3, status = $4 WHERE id = $5", expires, gib(st.UpGB), gib(st.DownGB), status, id)
}

func (w *botWorld) device(u db.User, d worldDevice) {
	slot, err := w.devices.Bind(w.ctx, u, domain.DeviceInfo{HWID: d.HWID, OS: d.OS, OSVersion: d.OSVersion, Model: d.Model, App: d.App}, false)
	w.must(err)
	var id int64
	err = w.st.DB.QueryRowContext(w.ctx, "UPDATE bound_devices SET name = $1, last_seen = $2 WHERE slot_id = $3 RETURNING id", d.Name, w.after(d.Seen), slot.ID).Scan(&id)
	w.same("a device of "+u.Name, id, d.ID, err)
	if d.UsedGB > 0 {
		w.exec("INSERT INTO slot_traffic (slot_id, up, down) VALUES ($1, 0, $2)", slot.ID, gib(d.UsedGB))
	}
}

// exec changes rows a scenario or the world names, at least one.
func (w *botWorld) exec(query string, args ...any) {
	w.t.Helper()
	res, err := w.st.DB.ExecContext(w.ctx, query, args...)
	w.must(err)
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		w.t.Fatalf("%s changed nothing (%v)", query, err)
	}
}

// adapters are the world's payment adapters, running, as the host's state.json tells of them.
func (w *botWorld) adapters() map[string]addons.Installed {
	running := map[string]addons.Installed{}
	for _, a := range w.world.Adapters {
		srv := httptest.NewServer(adapterOf(a))
		w.t.Cleanup(srv.Close)
		running[a.ID] = addons.Installed{Version: "1.0.0", Digest: "sha256:1", Status: "running", Listen: strings.TrimPrefix(srv.URL, "http://"), Token: "adapter-token"}
	}
	return running
}

// payHost is where the adapters' invoices are paid.
const payHost = "https://pay.example.com/"

// adapterOf is a payment adapter of protocol v1 without settings, which makes invoices.
func adapterOf(a worldAdapter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var answer any = map[string]any{}
		switch r.URL.Path {
		case "/v1/info":
			answer = map[string]any{"id": a.ID, "protocol": 1, "version": "1.0.0", "name": a.Name, "currencies": []string{"RUB"},
				"capabilities": []string{"webhook", "refund"}, "settings": []any{}}
		case "/v1/invoices":
			var in addons.InvoiceRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			ext := fmt.Sprintf("%s-%d", a.ID, in.PaymentID)
			answer = addons.Invoice{ExternalID: ext, PayURL: payHost + ext}
		}
		_ = json.NewEncoder(w).Encode(answer)
	})
}
