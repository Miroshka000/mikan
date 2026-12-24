package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/frontpage"
	"mikan/internal/nodeapi"
	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/bot/ask"
	"mikan/internal/panel/addons/v3alerts"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/ipgeo"
	"mikan/internal/panel/model"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/reach"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/tglink"
	"mikan/internal/tgapi"
)

// actionWorld is a panel with everything the calls of testdata/action_calls.json reach: the
// real API and domain over a store that is traced, nodes and services outside that only
// answer. The fixtures are made past the trace, on st.
type actionWorld struct {
	st          *store.Store
	trace       *storetest.Trace
	handler     http.Handler
	credentials map[string]string // the admin's session
	users       *domain.Users
	devices     *domain.Devices
	clock       atomic.Int64       // unix seconds
	named       int                // the fixtures made so far: their names differ
	interaction v3auth.Interaction // of the account an addon's call acts for ($account)
	manifest    string             // the hash of the addon's manifest
}

func (w *actionWorld) now() time.Time { return time.Unix(w.clock.Load(), 0) }

func newActionWorld(t *testing.T) *actionWorld {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	traced, trace, err := storetest.WithTrace(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { traced.Close() })
	w := &actionWorld{st: st, trace: trace}
	w.clock.Store(v3Start.Unix())
	if err := domain.Seed(ctx, st, w.now()); err != nil {
		t.Fatal(err)
	}
	admin, err := st.Q.CreateAdmin(ctx, db.CreateAdminParams{Username: "admin", PasswordHash: "x", CreatedAt: w.now().Unix()})
	if err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessions(st.Q, w.now, nil)
	cookie, sess, err := sessions.Create(ctx, admin.ID, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	w.credentials = map[string]string{"Cookie": auth.CookieName + "=" + cookie, "X-CSRF-Token": sess.CsrfToken}
	pool := domain.NewPool(st, w.now)
	w.users = domain.NewUsers(st, pool, noChanges{}, w.now)
	w.devices = domain.NewDevices(st, pool, noChanges{}, w.now)
	w.handler = w.api(t, traced, sessions)
	// A saved site is the process's own state as well.
	t.Cleanup(func() { frontpage.SetCustom(nil); frontpage.SetSite(nil) })
	w.install(t)
	w.make(t, "/custom-fields", map[string]any{"scope": "user", "key": "city", "label": "City", "kind": "text"})
	return w
}

// install is the addon that makes the calls, and a balance it may credit.
func (w *actionWorld) install(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	installAddon(func(query string, args ...any) { t.Helper(); w.exec(t, query, args...) })
	w.exec(t, `UPDATE addon_grants_v3 SET permissions = '{"accounts:link": {}, "billing:invoice": {}}'`)
	if err := w.st.DB.QueryRowContext(ctx, `SELECT manifest_sha256 FROM addon_installs`).Scan(&w.manifest); err != nil {
		t.Fatal(err)
	}
	cfg := billing.Config{Enabled: true, Balance: billing.BalanceConfig{Enabled: true, Currency: "RUB", Details: "card"}}
	for _, id := range []*int64{&cfg.TrialTariffID, &cfg.FreeTariffID} {
		if err := w.st.DB.QueryRowContext(ctx, `INSERT INTO tariffs (name, duration_days, created_at) VALUES ('for nothing', 3, 1) RETURNING id`).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := settings.Set(ctx, settings.New(w.st.Q), billing.KeyConfig, cfg); err != nil {
		t.Fatal(err)
	}
}

// waitingBot is a bot whose messages wait for good: what the panel notes of one Telegram took comes
// after the call, at no time a test knows.
type waitingBot struct{ out *tgapi.Outbox }

func newWaitingBot(now func() time.Time) waitingBot {
	return waitingBot{tgapi.NewOutbox(nil, tgapi.Limits{}, now, nil, nil)}
}

func (b waitingBot) Outbox() *tgapi.Outbox     { return b.out }
func (waitingBot) Client() *tgapi.Client       { return nil }
func (waitingBot) Lang(context.Context) string { return "ru" }
func (waitingBot) Go(f func())                 { f() }

func (w *actionWorld) api(t *testing.T, st *store.Store, sessions *auth.Sessions) http.Handler {
	t.Helper()
	pool := domain.NewPool(st, w.now)
	log := slog.New(slog.DiscardHandler)
	set, users, outbox := settings.New(st.Q), domain.NewUsers(st, pool, noChanges{}, w.now), (&newLinkBot{}).outbox(t)
	subBase := func(context.Context) string { return "https://203.0.113.10:21355/s" }
	shop := billing.New(billing.Deps{Store: st, Settings: set, Users: users, Log: log, Now: w.now, MaxLinks: model.MaxLinks})
	deps := Deps{
		Version: "test", Store: st, Settings: set, Sessions: sessions, Now: w.now, Log: log,
		AddonGate: &AddonGate{}, Billing: shop,
		AddonAlerts: v3alerts.New(v3alerts.Options{Store: st, Tell: func(context.Context, v3alerts.Notice) {}, Log: log, Now: w.now}),
		AddonQuestions: ask.New(ask.Deps{Store: st, Billing: shop, Bot: newWaitingBot(w.now), Told: func() {}, Log: log, Now: w.now,
			Links: tglink.New(tglink.Deps{Store: st, Settings: set, Users: users, Now: w.now})}),
		Telegram: botpanel.New(botpanel.Deps{Backend: &botpanel.Local{Store: st, Settings: set, SubBase: subBase, MiniApp: func() bool { return false }, Now: w.now},
			Outbox: func() *tgapi.Outbox { return outbox }, Log: log, Now: w.now}),
		IPLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), UserLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), TOTP: auth.NewTOTPGuard(),
		Users: users, Pool: pool, Changes: noChanges{}, Devices: domain.NewDevices(st, pool, noChanges{}, w.now),
		Packages: domain.NewPackages(st, w.now), Campaigns: domain.NewCampaigns(st, w.now),
		SubBase: subBase,
		Online:  func() map[string]nodeapi.Online { return nil },
	}
	withAnsweringNodes(t, &deps)
	handler, _, err := newAPI(deps, w.gate)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

// withAnsweringNodes gives the panel of d its nodes and what it asks of them outside: each is well and
// answers at once.
func withAnsweringNodes(t *testing.T, d *Deps) {
	t.Helper()
	d.Inbounds, d.Balancer = domain.NewInbounds(d.Store, nil, d.Now), domain.NewBalancer(d.Store, d.Now, d.Log)
	d.Routing = &domain.Routing{Store: d.Store, Now: d.Now, Resolve: routingResolve}
	d.Nodes = answeringNodes{}
	d.ResetSlots = func(context.Context, int64, []string) []nodesync.ConnReset {
		return []nodesync.ConnReset{{Node: store.LocalNode, Closed: 1}}
	}
	d.Geo = ipgeo.New(&http.Client{Transport: everyBaseSaysGermany{}}, d.Now)
	d.Reach = reach.New(globalpingURL(t), nil, d.Now)
}

// gate lets an addon's call (actionCall.Addon) in as the middleware does once it has decided it:
// with the installation and its live interaction. The key and the budgets of the call are what
// the test's companion stands for, so nothing here writes them. The admin's call goes through
// the middleware itself.
func (w *actionWorld) gate(h *handlers, ctx huma.Context, next func(huma.Context)) {
	if !v3auth.OnAddonListener(ctx.Context()) {
		h.middleware(ctx, next)
		return
	}
	mark, _ := ctx.Operation().Metadata[addonMarkKey].(addonauth.Mark)
	p := v3auth.Principal{IID: v3IID, Ref: v3Ref, Tier: addonauth.TierCommunity, ManifestSHA256: w.manifest,
		Grant: addonauth.Grant{mark.Scope: {Objects: []addonauth.Selector{addonauth.SelectorAll}}}}
	if mark.Interaction {
		p.Interaction = &w.interaction
	}
	next(huma.WithContext(ctx, action.With(v3auth.WithPrincipal(ctx.Context(), p), action.Call{Actor: action.Addon, AddonIID: p.IID, AddonRef: p.Ref})))
}

// answeringNodes are nodes that are all well and answer at once.
type answeringNodes struct{ NodeRuntime }

func (answeringNodes) Health(int64) (nodesync.HealthView, bool) {
	return nodesync.HealthView{OK: true, Health: nodeapi.Health{Version: "test"}}, true
}
func (n answeringNodes) CheckNow(_ context.Context, id int64) (nodesync.HealthView, bool) {
	return n.Health(id)
}
func (answeringNodes) Hello(int64) (nodesync.HelloView, bool) { return nodesync.HelloView{}, false }
func (answeringNodes) Diagnose(context.Context, int64) (nodeapi.Diagnosis, error) {
	return nodeapi.Diagnosis{}, nil
}
func (answeringNodes) SpeedTest(context.Context, int64) (nodeapi.SpeedTest, error) {
	return nodeapi.SpeedTest{PingMs: 10, DownBps: 1e8, UpBps: 1e8}, nil
}
func (answeringNodes) ServiceRegions(context.Context, int64) (nodeapi.ServiceRegions, error) {
	return nodeapi.ServiceRegions{}, nil
}
func (answeringNodes) NodesChanged() {}

// everyBaseSaysGermany answers for every geo base, whatever field it keeps the country in.
type everyBaseSaysGermany struct{}

func (everyBaseSaysGermany) RoundTrip(*http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	if _, err := rec.WriteString(`{"country": "DE", "country_code": "DE", "country_code2": "DE", "countryCode": "DE", "location": {"country_code": "DE"}}`); err != nil {
		return nil, err
	}
	return rec.Result(), nil
}

// globalpingURL is the address of a Globalping whose one probe opens every port.
func globalpingURL(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprint(rw, `{"id": "m1"}`)
			return
		}
		fmt.Fprint(rw, `{"status": "finished", "results": [{"probe": {"country": "RU"}, "result": {"status": "finished", "stats": {"total": 3, "rcv": 3}}}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (w *actionWorld) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// send sends body as the admin's session with ctx as the request's; nil: no body.
func (w *actionWorld) send(ctx context.Context, t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
	for name, value := range w.credentials {
		req.Header.Set(name, value)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req)
	return rec
}

// done sends a call that must succeed.
func (w *actionWorld) done(t *testing.T, method, path string, body any) []byte {
	t.Helper()
	got := w.send(context.Background(), t, method, "/api/v1"+path, body)
	if got.Code < http.StatusOK || got.Code >= http.StatusMultipleChoices {
		t.Fatalf("%s %s: %d %s", method, path, got.Code, got.Body)
	}
	return got.Body.Bytes()
}

// make has the API make an object: its id.
func (w *actionWorld) make(t *testing.T, path string, body any) int64 {
	t.Helper()
	var made struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(w.done(t, http.MethodPost, path, body), &made); err != nil || made.ID == 0 {
		t.Fatalf("POST %s made nothing: %v", path, err)
	}
	return made.ID
}

// actionFixtures are what one call of the table names with $. An object is made anew for the
// call that names it, so no call takes from another; all_… are the ids of a kind the panel has.
type actionFixtures struct {
	w    *actionWorld
	t    *testing.T
	made map[string]any
}

// actionPNG is an image as an upload carries it: the panel looks at the first bytes of it.
const actionPNG = "iVBORw0KGgoAAAAAAAAAAA=="

// get is the fixture name of this call, made the first time the call names it.
func (f *actionFixtures) get(name string) any {
	f.t.Helper()
	v, ok := f.made[name]
	if !ok {
		if path, body := f.object(name); path != "" {
			v = f.w.make(f.t, path, body)
		} else {
			v = f.value(name)
		}
		f.made[name] = v
	}
	return v
}

func (f *actionFixtures) id(name string) int64 {
	f.t.Helper()
	id, ok := f.get(name).(int64)
	if !ok {
		f.t.Fatalf("$%s is no id", name)
	}
	return id
}

// of is the API's path of the fixture name in a collection: /users/7.
func (f *actionFixtures) of(collection, name string) string {
	f.t.Helper()
	return fmt.Sprintf("/%s/%d", collection, f.id(name))
}

// name is one no fixture before had.
func (f *actionFixtures) name(what string) string {
	f.w.named++
	return fmt.Sprintf("%s-%d", what, f.w.named)
}

func (f *actionFixtures) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// object is a fixture the API makes: where, and of what; "" for one it does not.
func (f *actionFixtures) object(name string) (path string, body map[string]any) {
	f.t.Helper()
	switch name {
	case "campaign":
		return "/campaigns", map[string]any{"name": f.name(name)}
	case "folder":
		return "/folders", map[string]any{"name": f.name(name)}
	case "group":
		return "/groups", map[string]any{"name": f.name(name)}
	case "tariff":
		return "/tariffs", map[string]any{"name": f.name(name), "duration_days": 30, "reset_strategy": "period", "traffic_limit": 100 * domain.GiB}
	case "package":
		return "/packages", map[string]any{"name": f.name(name), "bytes": domain.GiB, "lifetime": "used"}
	case "pool":
		return "/pools", map[string]any{"name": f.name(name)}
	case "promocode":
		return "/promocodes", map[string]any{"code": strings.ToUpper(f.name("code")), "name": "", "description": "", "type": "percent", "value": 5, "currency": "", "enabled": true,
			"per_user_limit": 1, "discount_ttl": 0, "min_order": 0, "max_discount": 0, "tariff_ids": []int64{}, "first_purchase_only": false, "new_users_only": false}
	case "user_template":
		return "/user-templates", map[string]any{"name": f.name(name), "tariff_id": f.id("tariff")}
	case "section":
		return "/sections", map[string]any{"name": f.name(name)}
	case "doc":
		return "/sub-docs", map[string]any{"title": f.name(name), "emoji": "", "body": "text", "platform": "", "published": true}
	case "snippet":
		return "/sub-snippets", map[string]any{"slug": f.name(name), "name": name, "core": "mihomo", "body": "- MATCH,DIRECT"}
	case "template":
		return "/sub-templates", map[string]any{"core": "mihomo", "name": f.name(name), "body": "mode: rule"}
	case "routing_outbound":
		return "/routing/outbounds", map[string]any{"name": f.name(name), "type": "socks5", "server": "proxy.example.com", "port": 1080, "config": map[string]any{}, "enabled": true}
	case "routing_group":
		return "/routing/groups", map[string]any{"name": f.name(name), "strategy": "fallback", "members": []string{"direct"}, "enabled": true}
	case "routing_profile":
		return "/routing/profiles", map[string]any{"name": f.name(name)}
	case "routing_rule":
		return f.of("routing/profiles", "routing_profile") + "/rules", map[string]any{"match": map[string]any{"domains": []string{"example.com"}}, "target_kind": "direct", "enabled": true}
	case "inbound":
		// A node of its own: the ports of two inbounds never meet.
		return "/inbounds", map[string]any{"node_id": f.node(), "preset": "vless_reality_xhttp"}
	case "host":
		return f.of("inbounds", "inbound") + "/hosts", map[string]any{"address": "cdn.example.com", "port": 0, "sni": "", "host": "", "fingerprint": ""}
	}
	return "", nil
}

// value is any other fixture.
func (f *actionFixtures) value(name string) any {
	f.t.Helper()
	ctx, q := context.Background(), f.w.st.Q
	switch name {
	case "account":
		tgID := f.telegram()
		handles, err := v3store.NewHandles(q).Of(ctx, v3IID, []int64{tgID})
		f.must(err)
		f.w.interaction = v3auth.Interaction{IID: v3IID, Account: handles[tgID], TgID: tgID, Source: v3auth.InteractionBot}
		return handles[tgID]
	case "account_user":
		f.get("account")
		f.must(q.LinkTg(ctx, db.LinkTgParams{UserID: f.id("user"), TgID: f.w.interaction.TgID, CreatedAt: 1}))
		return f.id("user")
	case "balance_offer":
		f.w.exec(f.t, `UPDATE tariffs SET on_sale = 1, price_rub = 19900 WHERE id = $1`, f.id("tariff"))
		f.w.exec(f.t, `INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 100000, 1)`, f.w.interaction.TgID)
		return billing.OfferID(billing.KindRenew, f.id("tariff"), 30, 0)
	case "topup", "topup_with_amount":
		f.get("account")
		amount := 0
		if name == "topup_with_amount" {
			amount = 50000
		}
		var id int64
		f.must(f.w.st.DB.QueryRowContext(ctx, `INSERT INTO topups (tg_id, amount, currency, status, created_at) VALUES ($1, $2, 'RUB', 'draft', 1) RETURNING id`,
			f.w.interaction.TgID, amount).Scan(&id))
		return id
	case "picture":
		f.get("account")
		f.w.named++
		id := int64(f.w.named)
		f.w.exec(f.t, `INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, file_id, file_unique_id, at) VALUES ($1, $2, $3, 'incoming', 'file', $4, $5)`,
			v3IID, f.w.interaction.TgID, id, f.name("shot"), f.w.now().Unix())
		return id
	case "linked_user":
		f.must(q.LinkTg(ctx, db.LinkTgParams{UserID: f.id("user"), TgID: f.telegram(), CreatedAt: 1}))
		return f.id("user")
	case "campaign_start":
		var code string
		f.must(f.w.st.DB.QueryRowContext(ctx, `SELECT code FROM campaigns WHERE id = $1`, f.id("campaign")).Scan(&code))
		return domain.CampaignPrefix + code
	case "own_node":
		return store.LocalNode
	case "node":
		return f.node()
	case "user":
		u, err := f.w.users.Create(ctx, domain.CreateInput{Name: f.name(name), TariffID: f.id("tariff")})
		f.must(err)
		return u.ID
	case "name_pattern":
		return f.name("office") + "-{n}"
	case "expired_user":
		f.w.exec(f.t, `UPDATE users SET expires_at = $2 WHERE id = $1`, f.id("user"), f.w.now().Unix()-1)
		return f.id("user")
	case "user_with_next_tariff":
		f.w.done(f.t, http.MethodPut, f.of("users", "user")+"/next-tariff", map[string]any{"tariff_id": f.id("tariff")})
		return f.id("user")
	case "boosted_user":
		f.w.done(f.t, http.MethodPost, f.of("users", "user")+"/boost", map[string]any{"unlimited": true, "duration_minutes": 60})
		return f.id("user")
	case "torrent_user":
		now := f.w.now().Unix()
		_, err := q.AddTorrentHit(ctx, db.AddTorrentHitParams{UserID: f.id("user"), NodeID: sql.NullInt64{Int64: store.LocalNode, Valid: true},
			Ip: "198.51.100.7", Inbound: "in", Network: "tcp", Kind: "tracker", Dest: "tracker.example.org:80", Hits: 1, At: now, BannedUntil: now + 3600})
		f.must(err)
		return f.id("user")
	case "device":
		return f.device(f.name("phone-0123456789"))
	case "shared_device":
		return f.device("")
	case "ban":
		ban, err := f.w.devices.Ban(ctx, f.id("user"), f.id("device"), 1)
		f.must(err)
		return ban.ID
	case "default_host":
		hosts, err := q.ListInboundHosts(ctx, f.id("inbound"))
		f.must(err)
		return hosts[0].ID
	case "balance_group":
		group, node := f.name("balance"), f.node()
		f.must(q.SetNodeBalance(ctx, db.SetNodeBalanceParams{BalanceGroup: group, UpdatedAt: 1, ID: node}))
		f.must(q.AssignNode(ctx, db.AssignNodeParams{UserID: f.id("user"), BalanceGroup: group, NodeID: node, AssignedAt: 1}))
		return group
	case "group_image":
		f.w.done(f.t, http.MethodPut, f.of("groups", "group")+"/page/images/logo", map[string]any{"data": actionPNG})
		return "logo"
	case "page_image":
		f.w.done(f.t, http.MethodPut, "/sub-page/images/background", map[string]any{"data": actionPNG})
		return "background"
	case "app_with_icon":
		f.w.done(f.t, http.MethodPut, "/sub-page/apps/happ/icon", map[string]any{"data": actionPNG})
		return "happ"
	case "page":
		return subpage.Default()
	case "all_tariffs":
		return f.ids(`SELECT id FROM tariffs WHERE archived = 0 ORDER BY id DESC`)
	case "all_folders":
		f.id("folder")
		return f.ids(`SELECT id FROM user_folders ORDER BY id DESC`)
	case "all_groups":
		f.id("group")
		return f.ids(`SELECT id FROM user_groups ORDER BY id DESC`)
	case "all_sections":
		f.id("section")
		return f.ids(`SELECT id FROM server_sections ORDER BY id DESC`)
	case "all_hosts":
		f.id("host")
		return f.ids(`SELECT id FROM inbound_hosts ORDER BY id DESC`)
	}
	f.t.Fatalf("no fixture $%s", name)
	return nil
}

// telegram is a Telegram account that wrote to the bot.
func (f *actionFixtures) telegram() int64 {
	f.t.Helper()
	f.w.named++
	f.w.exec(f.t, `INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES ($1, 1, 1)`, f.w.named)
	return int64(f.w.named)
}

// node adds a remote node: its id.
func (f *actionFixtures) node() int64 {
	f.t.Helper()
	name := f.name("node")
	address := fmt.Sprintf("1.1.%d.%d", f.w.named/256, f.w.named%256) // public, and nothing here dials it
	n, err := f.w.st.Q.CreateNode(context.Background(), db.CreateNodeParams{Name: name, Address: address + ":25305", PublicHost: address, CreatedAt: 1, UpdatedAt: 1})
	f.must(err)
	return n.ID
}

// device binds a device of hwid ("": an app that sends none) to the call's user: its id.
func (f *actionFixtures) device(hwid string) int64 {
	f.t.Helper()
	ctx := context.Background()
	u, err := f.w.st.Q.GetUser(ctx, f.id("user"))
	f.must(err)
	_, err = f.w.devices.Bind(ctx, u, domain.DeviceInfo{HWID: hwid, OS: "Android", App: "happ/1.0"}, false)
	f.must(err)
	d, err := f.w.st.Q.GetBoundDevice(ctx, db.GetBoundDeviceParams{UserID: u.ID, Hwid: hwid})
	f.must(err)
	return d.ID
}

// ids are the ids query selects.
func (f *actionFixtures) ids(query string) []int64 {
	f.t.Helper()
	rows, err := f.w.st.DB.QueryContext(context.Background(), query)
	f.must(err)
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		f.must(rows.Scan(&id))
		ids = append(ids, id)
	}
	f.must(rows.Err())
	return ids
}
