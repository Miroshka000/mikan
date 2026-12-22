package botpanel

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbot"
	"mikan/test/fakes/telegram"
)

// The world of the screens' snapshots: a panel as testdata/addons-v3/bot-golden/world.json
// says it is, with the bot's screens on it. The file is data alone, so that another bot can be
// put on the same panel and held to the same snapshots.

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
	// subscriptionState is what a scenario changes of a subscription, too.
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

// stage is a panel built from the world and the bot's screens on it. It stands still between
// the steps of a scenario: settle waits for everything a step set off.
type stage struct {
	t       *testing.T
	ctx     context.Context
	world   worldFile
	lang    string
	st      *store.Store
	set     *settings.Settings
	tg      *telegram.Server
	gate    *tgate.Gateway
	billing *billing.Service
	users   *domain.Users
	devices *domain.Devices
	bot     *tgbot.Bot
	panel   *Panel
	calls   sync.WaitGroup // what the bot runs aside (tgbot.Deps.Go)
	seen    int64          // the last event of the feed the bot was handed

	mu      sync.Mutex
	now     time.Time
	refused map[string]string // an RPC method: the code its next call gets
	members map[int64]string  // who is in the channel
}

func (s *stage) clock() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

// must fails the test for an error of the stage's own work.
func (s *stage) must(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

func newStage(t *testing.T, world worldFile, lang string) *stage {
	t.Helper()
	s := &stage{t: t, world: world, lang: lang, now: world.Now, refused: map[string]string{}, members: map[int64]string{}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.ctx = ctx
	st, err := storetest.Open(ctx, t.TempDir())
	s.must(err)
	t.Cleanup(func() { st.Close() })
	s.st, s.set = st, settings.New(st.Q)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s.settings()
	s.tariffs()
	s.must(domain.Seed(ctx, st, s.now))
	s.packages()
	pool := domain.NewPool(st, s.clock)
	s.users, s.devices = domain.NewUsers(st, pool, noChanges{}, s.clock), domain.NewDevices(st, pool, noChanges{}, s.clock)
	s.subscriptions()
	s.tg = telegram.New(telegram.Config{Now: s.clock})
	s.tg.Answer("getChatMember", s.member)
	api := httptest.NewServer(s.tg)
	t.Cleanup(api.Close)
	subBase := func(context.Context) string { return world.SubBase }
	s.billing = billing.New(billing.Deps{Store: st, Settings: s.set, Users: s.users, Log: log, Now: s.clock, MaxLinks: model.MaxLinks, Addons: s.adapters(log), SubBase: subBase})
	s.gate = tgate.New(tgate.Deps{Store: st, Settings: s.set, API: api.URL, Log: log, Now: s.clock, Limits: fast, Billing: s.billing})
	s.billing.SetTelegram(s.gate)
	for _, a := range world.Adapters {
		_, err := s.billing.SetAddonConfig(ctx, a.ID, true, nil)
		s.must(err)
	}
	local := &Local{Store: st, Settings: s.set, Binder: s.devices, Users: s.users, Billing: s.billing, Gateway: s.gate,
		SubBase: subBase, MiniApp: func() bool { return true }, Now: s.clock}
	mux := http.NewServeMux()
	mux.Handle("POST /bot/{method}", s.refusing(RPCHandler(local)))
	rpc := httptest.NewServer(mux)
	t.Cleanup(rpc.Close)
	s.run()
	s.bot = tgbot.New(tgbot.Deps{Backend: tgbot.NewRemote(rpc.URL, "token", nil), Client: s.gate.Client(), Outbox: s.gate.Outbox(), Go: s.calls.Go, Log: log, Now: s.clock})
	s.panel = New(Deps{Backend: local, Outbox: s.gate.Outbox, Emit: s.emit, Log: log, Now: s.clock})
	return s
}

// run starts the gateway. It has no handler: it takes the payments and makes the accounts
// known, and the stage hands the bot its updates once that is done.
func (s *stage) run() {
	stopped := make(chan struct{})
	ctx, stop := context.WithCancel(s.ctx)
	go func() {
		defer close(stopped)
		s.gate.Run(ctx)
	}()
	s.t.Cleanup(func() {
		stop()
		<-stopped
	})
	deadline := time.Now().Add(patience)
	for !s.gate.Status().Running {
		if time.Now().After(deadline) {
			s.t.Fatalf("the gateway did not start: %+v", s.gate.Status())
		}
		time.Sleep(time.Millisecond)
	}
}

// member is getChatMember: the bot is an admin of the channel.
func (s *stage) member(c telegram.Call) (any, *telegram.Refusal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.members[c.Int("user_id")]
	switch {
	case c.Int("user_id") == telegram.DefaultBot.ID:
		status = "administrator"
	case status == "":
		status = "left"
	}
	return map[string]any{"status": status}, nil
}

// refusing answers a call of the bot with the code a scenario asked for, as the panel would.
func (s *stage) refusing(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.PathValue("method")
		s.mu.Lock()
		code, refused := s.refused[method]
		delete(s.refused, method)
		s.mu.Unlock()
		if refused {
			rpcWrite(w, http.StatusOK, map[string]any{"error": tgbot.RPCError{Code: code, Message: code}})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// settings writes the panel's and the bot's settings, the bot switched on.
func (s *stage) settings() {
	values := map[string]any{tgate.KeyEnabled: true, tgate.KeyToken: "123:test", settings.KeyDefaultLang: s.lang}
	for k, v := range s.world.Settings {
		values[k] = v
	}
	for k, v := range values {
		s.must(settings.Set(s.ctx, s.set, k, v))
	}
	s.setBilling(nil)
	s.setBot(nil)
}

// setBilling saves the world's sales settings with over on them.
func (s *stage) setBilling(over json.RawMessage) {
	var c billing.Config
	s.overlay(&c, s.world.Billing, over)
	s.must(settings.Set(s.ctx, s.set, billing.KeyConfig, c))
}

// setBot saves the default bot with the world's changes and over on them.
func (s *stage) setBot(over json.RawMessage) {
	c := bottext.Default(s.lang)
	s.overlay(&c, s.world.Bot, over)
	s.must(c.Validate())
	s.must(settings.Set(s.ctx, s.set, tgate.KeyConfig, c))
}

func (s *stage) overlay(v any, layers ...json.RawMessage) {
	s.t.Helper()
	for _, l := range layers {
		if len(l) == 0 {
			continue
		}
		d := json.NewDecoder(strings.NewReader(string(l)))
		d.DisallowUnknownFields()
		s.must(d.Decode(v))
	}
}

func gib(n float64) int64 { return int64(n * float64(domain.GiB)) }

// some is a value the panel keeps, 0 for none.
func some(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: n != 0} }

// same fails unless the panel gave what the world says is id the id it says.
func (s *stage) same(what string, got, want int64, err error) {
	s.t.Helper()
	if err != nil || got != want {
		s.t.Fatalf("%s has id %d in world.json, the panel gave %d (%v)", what, want, got, err)
	}
}

func (s *stage) tariffs() {
	for _, g := range s.world.Groups {
		p, err := s.st.Q.CreateTrafficPool(s.ctx, db.CreateTrafficPoolParams{Name: g.Name, CreatedAt: s.now.Unix()})
		s.same("group "+g.Name, p.ID, g.ID, err)
		_, err = storetest.ServePool(s.ctx, s.st.Q, p.ID)
		s.must(err)
	}
	for i, t := range s.world.Tariffs {
		s.tariff(t, int64(i))
	}
}

func (s *stage) tariff(t worldTariff, sort int64) {
	q := s.st.Q
	reset := t.Reset
	if reset == "" {
		reset = "none"
	}
	made, err := q.CreateTariff(s.ctx, db.CreateTariffParams{Name: t.Name, TrafficLimit: some(gib(t.GB)), DurationDays: t.Days, DeviceLimit: some(t.Devices),
		ResetStrategy: reset, Sort: sort, CreatedAt: s.now.Unix(), BillingDay: some(t.BillingDay), PriceStars: some(t.Stars), PriceRub: some(t.Rub),
		OnSale: map[bool]int64{true: 1}[t.OnSale], SpeedLimit: some(t.Speed), Description: t.Description})
	s.same("tariff "+t.Name, made.ID, t.ID, err)
	terms := make([]domain.Term, len(t.Terms))
	for i, term := range t.Terms {
		terms[i] = domain.Term{Days: term.Days, PriceStars: some(term.Stars), PriceRub: some(term.Rub)}
	}
	s.must(domain.SetTariffTerms(s.ctx, q, t.ID, terms))
	if t.DeviceMode != "" {
		s.must(q.SetTariffDeviceMode(s.ctx, db.SetTariffDeviceModeParams{DeviceMode: t.DeviceMode, ID: t.ID}))
	}
	s.must(q.SetTariffExtraDevices(s.ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: some(t.ExtraDevices.Stars), DevicePriceRub: some(t.ExtraDevices.Rub),
		DeviceExtraMax: t.ExtraDevices.Max, ID: t.ID}))
	for _, g := range t.Groups {
		s.must(q.AddTariffPool(s.ctx, db.AddTariffPoolParams{TariffID: t.ID, PoolID: g.ID, Mode: g.Mode, TrafficLimit: some(gib(g.GB))}))
	}
}

// packages come after the tariffs, which name the ones they give.
func (s *stage) packages() {
	catalog := domain.NewPackages(s.st, s.clock)
	for i, p := range s.world.Packages {
		made, err := catalog.Create(s.ctx, domain.PackageInput{Name: p.Name, Bytes: gib(p.GB), PoolID: p.Group, Lifetime: p.Lifetime, Days: p.Days,
			PriceStars: some(p.Stars), PriceRub: some(p.Rub), OnSale: true, Sort: int64(i)})
		s.same("package "+p.Name, made.ID, p.ID, err)
	}
	for _, t := range s.world.Tariffs {
		if len(t.Gifts) == 0 {
			continue
		}
		row, err := s.st.Q.GetTariff(s.ctx, t.ID)
		s.must(err)
		s.must(domain.SetTariffGifts(s.ctx, s.st.Q, row, t.Gifts))
	}
}

func (s *stage) subscriptions() {
	q := s.st.Q
	for _, a := range s.world.Accounts {
		s.must(q.UpsertTgChat(s.ctx, db.UpsertTgChatParams{TgID: a.ID, Username: a.Username, FirstName: a.FirstName, CreatedAt: s.now.Unix(), UpdatedAt: s.now.Unix()}))
	}
	for _, sub := range s.world.Subscriptions {
		u, err := s.users.Create(s.ctx, domain.CreateInput{Name: sub.Name, TariffID: sub.Tariff})
		s.same("subscription "+sub.Name, u.ID, sub.ID, err)
		s.state(u.ID, sub.subscriptionState)
		if sub.Account != "" {
			s.link(sub.Account, u.ID)
		}
		for _, g := range sub.Groups {
			s.exec("UPDATE user_pools SET used_down = $1 WHERE user_id = $2 AND pool_id = $3", gib(g.UsedGB), u.ID, g.ID)
		}
		for _, d := range sub.Devices {
			s.device(u, d)
		}
	}
}

// state puts a subscription in a state: the term, the traffic and the switch, all of them.
func (s *stage) state(id int64, st subscriptionState) {
	expires := sql.NullInt64{}
	if !st.Forever {
		expires = some(s.after(st.Expires))
	}
	status := "active"
	if st.Disabled {
		status = "disabled"
	}
	s.exec("UPDATE users SET expires_at = $1, used_up = $2, used_down = $3, status = $4 WHERE id = $5", expires, gib(st.UpGB), gib(st.DownGB), status, id)
}

// after is the moment d from now, unix seconds.
func (s *stage) after(d string) int64 {
	s.t.Helper()
	dur, err := time.ParseDuration(d)
	s.must(err)
	return s.clock().Add(dur).Unix()
}

func (s *stage) link(account string, user int64) {
	s.must(s.st.Q.LinkTg(s.ctx, db.LinkTgParams{UserID: user, TgID: s.account(account).ID, CreatedAt: s.clock().Unix()}))
}

func (s *stage) account(name string) worldAccount {
	s.t.Helper()
	a, ok := s.world.Accounts[name]
	if !ok {
		s.t.Fatalf("no account %q in world.json", name)
	}
	return a
}

func (s *stage) device(u db.User, d worldDevice) {
	slot, err := s.devices.Bind(s.ctx, u, domain.DeviceInfo{HWID: d.HWID, OS: d.OS, OSVersion: d.OSVersion, Model: d.Model, App: d.App}, false)
	s.must(err)
	var id int64
	err = s.st.DB.QueryRowContext(s.ctx, "UPDATE bound_devices SET name = $1, last_seen = $2 WHERE slot_id = $3 RETURNING id", d.Name, s.after(d.Seen), slot.ID).Scan(&id)
	s.same("a device of "+u.Name, id, d.ID, err)
	if d.UsedGB > 0 {
		s.exec("INSERT INTO slot_traffic (slot_id, up, down) VALUES ($1, 0, $2)", slot.ID, gib(d.UsedGB))
	}
}

// exec changes rows a scenario or the world names, at least one.
func (s *stage) exec(query string, args ...any) {
	s.t.Helper()
	res, err := s.st.DB.ExecContext(s.ctx, query, args...)
	s.must(err)
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		s.t.Fatalf("%s changed nothing (%v)", query, err)
	}
}

// adapters is the marketplace with the world's payment adapters running.
func (s *stage) adapters(log *slog.Logger) *addons.Manager {
	dir := s.t.TempDir()
	state := addons.State{Adapters: map[string]addons.Installed{}}
	for _, a := range s.world.Adapters {
		srv := httptest.NewServer(adapterOf(a))
		s.t.Cleanup(srv.Close)
		state.Adapters[a.ID] = addons.Installed{Version: "1.0.0", Digest: "sha256:1", Status: "running", Listen: strings.TrimPrefix(srv.URL, "http://"), Token: "adapter-token"}
	}
	raw, err := json.Marshal(state)
	s.must(err)
	s.must(os.MkdirAll(filepath.Join(dir, "addons"), 0o755))
	s.must(os.WriteFile(filepath.Join(dir, "addons", "state.json"), raw, 0o600))
	return addons.New(dir, "", "dev", log, s.clock)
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
