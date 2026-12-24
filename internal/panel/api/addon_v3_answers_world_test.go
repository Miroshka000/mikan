package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/nodeapi"
	"mikan/internal/nodehello"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/ipgeo"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/reach"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/subsrc"
)

// What the world of the answers keeps from every addon, put where the panel really has it. The
// API of the remote node is on loopback, so that "Check node" is refused its ports at once.
const (
	answersNodeAPI    = "127.0.9.9"
	answersNodeHost   = "203.0.113.5"
	answersNodeDomain = "far.example.net"
	answersNodeIPv6   = "2001:db8:5::5"
	answersSubAddress = "203.0.113.10:21355" // where every subscription link leads
	answersProxyPass  = "proxy-password-4711"
	answersAPIKey     = apiKeyPrefix + "LeakedKeyLeakedKeyLeakedKeyLeakedKey01"
	answersUserName   = "Annabel Leaks"
	answersHWID       = "phone-0123456789" // of the device onlineWithDevice binds
	answersGroup      = "eu"               // the balance group of the remote node

	answersAccount   = 7_700_004_711 // the subscriber's in Telegram
	answersTgName    = "annabel_tg"
	answersDevice    = "Annabels phone"
	answersBanned    = "Annabels tablet"
	answersStranger  = "Ivan Strangers" // invited by the subscriber, no subscriber of the grant's
	answersAdmin     = 90_000_004_711   // an admin's id
	answersAdminName = "boss-of-the-panel"

	outboundPassword = "the outbound's password"
)

// realityKey is the server's key in the template of a REALITY inbound.
var realityKey = regexp.MustCompile(`private-key: "?([A-Za-z0-9_-]+)`)

// answersWorld is v3World with the whole panel behind it and something in every answer the
// classes of fields.yaml cut: two nodes, the panel's own leaving through the remote one, a
// subscriber with a device, traffic, reports and a history, the admin's lists and texts.
type answersWorld struct {
	*v3World
	full     addonauth.Grant // every scope with every class it offers
	nameless addonauth.Grant // full without the class pii
	far      int64           // the remote node
	tariff   int64
	user     int64
	spare    int64 // a second bound device, which the run renames
	inbound  int64 // the own node's, REALITY, leaving through the remote node
	report   int64
	group    int64
	folder   int64
	pool     int64 // a group of servers, with none in it
	template int64 // of clients, the one the run changes
	profile  int64 // of a subscription, a text of the admin's own
	// secrets are what no answer to an addon may hold, by what each is; personal is who the
	// subscriber is, which the class pii alone opens.
	secrets, personal map[string]string
	// lists are the lists of objects of the answers, whether any of them had an object in it.
	lists map[string]bool
}

func newAnswersWorld(t *testing.T) *answersWorld {
	t.Helper()
	w := answersOver(newV3World(t), (*answersWorld).wholePanel)
	// Official is getmikan/* of the catalog alone (§2.1, §2.5); it may hold every scope.
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	w.full, w.nameless = everyScope(true), everyScope(false)
	w.grantAll(w.full)
	return w
}

// answersOver fills the panel of v; behind gives it what stands behind the API once the nodes are there.
func answersOver(v *v3World, behind func(w *answersWorld)) *answersWorld {
	v.t.Helper()
	w := &answersWorld{v3World: v, secrets: map[string]string{
		"the node's API address":           answersNodeAPI,
		"the node's host":                  answersNodeHost,
		"the node's domain":                answersNodeDomain,
		"the node's IPv6":                  answersNodeIPv6,
		"the address of the subscriptions": answersSubAddress,
		"an API key":                       answersAPIKey,
		"a device's HWID":                  answersHWID,
		"a person of an imported payment":  answersStranger,
		"an admin's name":                  answersAdminName,
		"an admin's id":                    strconv.Itoa(answersAdmin),
		outboundPassword:                   answersProxyPass,
	}, personal: map[string]string{
		"the subscriber's name":             answersUserName,
		"the subscriber's account":          strconv.Itoa(answersAccount),
		"the subscriber's name in Telegram": answersTgName,
		"the name of a device":              answersDevice,
		"the name of a banned device":       answersBanned,
		"the network the subscriber is in":  strings.TrimSuffix(v3OnlineIPs[0], "77"),
	}, lists: map[string]bool{}}
	w.addNodes()
	behind(w)
	w.addSubscriber()
	w.addTraffic()
	w.addHistory()
	w.addMoney()
	w.addAdminsLists()
	w.addAdminsTexts()
	return w
}

// wholePanel puts behind the world the API with every service the answers come from; the nodes,
// Globalping and the geo bases are faked, and each says an address of the node when it can.
func (w *answersWorld) wholePanel() {
	w.t.Helper()
	st, set, log := w.st, settings.New(w.st.Q), slog.New(slog.DiscardHandler)
	pool, limiter := domain.NewPool(st, w.now), v3auth.NewLimiter()
	devices := domain.NewDevices(st, pool, noChanges{}, w.now)
	subBase := func(context.Context) string { return "https://" + answersSubAddress + "/s" }
	config := subsrc.ConfigDeps{Settings: set, Q: st.Q, Pages: subpage.NewService(st.Q), Log: log, Now: w.now, SubBase: subBase}
	subs := subsrc.NewHandler(st, func(ctx context.Context) (subsrc.Config, error) { return subsrc.LoadConfig(ctx, config) }, nil, w.now, devices, false)
	globalping := httptest.NewServer(http.HandlerFunc(fakeGlobalping))
	w.t.Cleanup(globalping.Close)
	objects := v3auth.NewObjectResolver(v3auth.ObjectStores{Access: v3store.NewObjectAccess(st.Q),
		Subscriptions: v3store.NewSubscriptions(st.Q, w.now), Events: v3store.NewFeed(st), Chats: v3store.NewChats(st.Q), Handles: v3store.NewHandles(st.Q)}, w.now)
	var err error
	w.handler, w.panel, err = New(Deps{
		Version: "0.5.4", Store: st, Settings: set, Sessions: auth.NewSessions(st.Q, w.now, nil), Now: w.now, Log: log,
		IPLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), UserLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), TOTP: auth.NewTOTPGuard(),
		Users: w.users, Pool: pool, Changes: noChanges{}, Devices: devices, Inbounds: domain.NewInbounds(st, nil, w.now), Balancer: domain.NewBalancer(st, w.now, log),
		Packages: domain.NewPackages(st, w.now), Campaigns: domain.NewCampaigns(st, w.now),
		Billing: billing.New(billing.Deps{Store: st, Settings: set, Users: w.users, Log: log, Now: w.now}),
		Routing: &domain.Routing{Store: st, Now: w.now, Resolve: routingResolve, Geo: answersGeo{}}, Nodes: w.nodes(),
		Reach: reach.New(globalping.URL, globalping.Client(), w.now), Geo: ipgeo.New(&http.Client{Transport: fakeGeoBases{}}, w.now),
		SubBase: subBase, Online: w.liveOnline, NodeOnline: w.nodeOnline,
		ResetSlots: func(context.Context, int64, []string) []nodesync.ConnReset {
			return []nodesync.ConnReset{{Node: w.far, Closed: 2}}
		},
		HappLink: subs.HappLink, RoutesPreview: subs.Preview, CheckTemplate: subs.CheckTemplate, TemplatePreview: subs.PreviewTemplate, ServerNames: subs.ServerNames, SubPreview: subs.PreviewUser,
		AddonGate: &AddonGate{Peers: w.host, Tokens: w.tokens, Limits: limiter, Objects: objects, Idempotency: v3store.NewIdempotency(st.Q), Budgets: v3store.Budgets{}, Tx: st.Tx,
			Access: v3store.NewObjectAccess(st.Q), Journal: audit.Journal{}, Handles: v3store.NewHandles(st.Q)},
		AddonsV3: true,
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

// answersNodes are the nodes as they answer the panel: their words hold their addresses.
type answersNodes struct {
	NodeRuntime
	health nodesync.HealthView
}

func (w *answersWorld) nodes() *answersNodes {
	w.t.Helper()
	listen := fmt.Sprintf("listen tcp %s:443: bind: address already in use", answersNodeHost)
	own, err := w.st.Q.GetInbound(context.Background(), w.inbound)
	if err != nil {
		w.t.Fatal(err)
	}
	return &answersNodes{health: nodesync.HealthView{OK: true, Error: "dial tcp " + answersNodeHost + ":443: i/o timeout", CheckedAt: w.now(),
		Listeners: []nodeapi.ListenerStatus{{Name: own.Name, Error: listen, Code: nodeapi.ListenerAddrInUse}, {Name: nodeapi.RelayListener, Error: listen}},
		Ports:     map[string]string{own.Name: own.Port, nodeapi.RelayListener: w.relayPort()},
		Health: nodeapi.Health{Version: "0.5.4", Core: "1.19.32", StartedAt: w.now(), Conns: 3, System: nodeapi.System{CPUPercent: 7},
			Update:  &nodeapi.UpdateStatus{State: nodeapi.UpdateFailed, Version: "0.5.5", From: "0.5.4", Error: "lookup ghcr.io on " + answersNodeHost + ":53: no such host"},
			IPv6:    &nodeapi.IPv6Status{Addr: answersNodeIPv6, OK: true},
			Routing: &nodeapi.RoutingStatus{Rules: 1, Skipped: []nodeapi.RoutingSkip{{Name: "EXT-1", Reason: nodeapi.SkipExtPrivate}}}}}}
}

func (w *answersWorld) relayPort() string {
	w.t.Helper()
	r, err := w.st.Q.GetNodeRelay(context.Background(), w.far)
	if err != nil {
		w.t.Fatal(err)
	}
	return r.Port
}

func (n *answersNodes) Health(int64) (nodesync.HealthView, bool) { return n.health, true }

func (n *answersNodes) CheckNow(context.Context, int64) (nodesync.HealthView, bool) {
	return n.health, true
}

func (n *answersNodes) NodesChanged() {}

func (n *answersNodes) Hello(int64) (nodesync.HelloView, bool) {
	return nodesync.HelloView{At: n.health.CheckedAt, Result: nodehello.Result{OK: true, SeenIP: answersNodeHost, Host: answersNodeAPI}}, true
}

func (n *answersNodes) Diagnose(context.Context, int64) (nodeapi.Diagnosis, error) {
	return nodeapi.Diagnosis{Items: []nodeapi.DiagItem{{ID: "ipv6", Status: nodeapi.CheckFail, Code: "timeout",
		Params: map[string]string{"addr": answersNodeIPv6}, Detail: "dial tcp [" + answersNodeIPv6 + "]:443: i/o timeout"}}}, nil
}

func (n *answersNodes) Probe(context.Context, int64, string) (nodeapi.ProbeResult, error) {
	return nodeapi.ProbeResult{OK: true, IP: answersNodeHost, Colo: "FRA", Error: "the first try from " + answersNodeHost + " broke off", CheckedAt: n.health.CheckedAt}, nil
}

func (n *answersNodes) SpeedTest(context.Context, int64) (nodeapi.SpeedTest, error) {
	return nodeapi.SpeedTest{PingMs: 12, DownBps: 1e6, Error: "upload: read tcp " + answersNodeHost + ":40112: connection reset"}, nil
}

func (n *answersNodes) ServiceRegions(context.Context, int64) (nodeapi.ServiceRegions, error) {
	return nodeapi.ServiceRegions{IPv4: answersNodeHost, IPv6: answersNodeIPv6,
		Services: []nodeapi.ServiceRegion{{Service: "google", V4: nodeapi.RegionAnswer{Country: "DE"}, V6: nodeapi.RegionAnswer{Error: "no_ip"}}}}, nil
}

// answersGeo are geo bases that know every name.
type answersGeo struct{ domain.GeoBases }

func (answersGeo) Loaded(string) bool                    { return true }
func (answersGeo) Known(string, string) bool             { return true }
func (answersGeo) Asset(string) (nodeapi.GeoAsset, bool) { return nodeapi.GeoAsset{}, false }

// fakeGlobalping starts every measurement and has it finished at the first look: a home network
// of Russia the port opens for.
func fakeGlobalping(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"id":"m1"}`)
		return
	}
	_, _ = io.WriteString(w, `{"status":"finished","results":[{"probe":{"country":"RU","city":"Moscow","asn":8359,"network":"MTS","tags":["eyeball-network"]},`+
		`"result":{"status":"finished","stats":{"total":3,"rcv":3,"avg":61.4}}}]}`)
}

// fakeGeoBases answers for every geo base that the address is in Germany.
type fakeGeoBases struct{}

func (fakeGeoBases) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"country":"DE"}`))}, nil
}

// addNodes adds the remote node with a protocol, and one of the own node's that leaves through
// it: the remote one's relay shows a site of its own, so the name it goes by is the node's.
func (w *answersWorld) addNodes() {
	w.t.Helper()
	ctx := context.Background()
	far, err := w.st.Q.CreateNode(ctx, db.CreateNodeParams{Name: "far", Address: answersNodeAPI + ":31234", PublicHost: answersNodeHost, Domain: answersNodeDomain, CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		w.t.Fatal(err)
	}
	w.far = far.ID
	w.exec(`UPDATE nodes SET ipv6_host = $1, balance_group = $2, capacity = 10 WHERE id = $3`, answersNodeIPv6, answersGroup, far.ID)
	inbounds := domain.NewInbounds(w.st, nil, w.now)
	for _, port := range []string{"8443", "8444"} {
		if _, err := inbounds.Create(ctx, domain.NewInbound{NodeID: far.ID, Preset: "vless_reality_vision", Port: port}); err != nil {
			w.t.Fatal(err)
		}
	}
	w.exec(`UPDATE inbounds SET enabled = 0 WHERE node_id = $1 AND port = '8444'`, far.ID) // left out of the subscription
	own, err := inbounds.Create(ctx, domain.NewInbound{Preset: "vless_reality_vision", Port: "9443", Outbound: "node", ExitNodeID: far.ID})
	if err != nil {
		w.t.Fatal(err)
	}
	w.inbound = own.ID
	key := realityKey.FindStringSubmatch(own.Config)
	if key == nil {
		w.t.Fatal("a REALITY inbound without its key")
	}
	w.secrets["the REALITY key"] = key[1]
	w.exec(`UPDATE node_relays SET config = replace(config, 'www.microsoft.com', $1) WHERE node_id = $2`, answersNodeDomain, far.ID)
	items, err := json.Marshal([]domain.ProfileItem{{Preset: "custom", Config: own.Config, Fields: map[string]any{"reality-config": map[string]any{"private-key": key[1]}},
		Port: "8443", Dest: answersNodeDomain + ":443", DisplayName: "DE", Tags: []string{"eu"}}})
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`INSERT INTO node_profiles (name, description, items, created_at, updated_at) VALUES ('Standard', $1, $2, 1, 1)`, "bought with "+answersAPIKey, string(items))
}

// addSubscriber makes the subscriber online with a bound device; the problem report holds what
// an app's log may: the link, a slot's key, the server's address.
func (w *answersWorld) addSubscriber() {
	w.t.Helper()
	ctx := context.Background()
	w.user = w.onlineWithDevice()
	w.exec(`UPDATE users SET name = $1 WHERE id = $2`, answersUserName, w.user)
	u, err := w.st.Q.GetUser(ctx, w.user)
	if err != nil {
		w.t.Fatal(err)
	}
	slot, err := w.st.Q.GetSlot(ctx, u.SlotID.Int64)
	if err != nil {
		w.t.Fatal(err)
	}
	w.tariff = u.TariffID.Int64
	w.exec(`UPDATE bound_devices SET name = $1 WHERE user_id = $2`, answersDevice, w.user)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1)`, w.user, answersAccount)
	w.exec(`INSERT INTO tg_chats (tg_id, username, first_name, created_at, updated_at) VALUES ($1, $2, $3, 1, 1)`, answersAccount, answersTgName, answersUserName)
	// The spare device shares the slot: only its name is of use here.
	w.spare = w.insertID(`INSERT INTO bound_devices (user_id, hwid, slot_id, created_at, last_seen) SELECT user_id, $1, slot_id, 1, 1 FROM bound_devices WHERE user_id = $2 RETURNING id`,
		answersHWID+"-3", w.user)
	w.secrets["the subscription's token"], w.secrets["a slot's uuid"] = u.SubToken, slot.Uuid
	w.report, err = w.st.Q.AddAppReport(ctx, db.AddAppReportParams{UserID: w.user, At: w.now().Unix(), App: "mikan/1.5.0", Agent: "Mikan/1.5.0", Ip: v3OnlineIPs[0],
		Os: "Android", OsVersion: "15", Model: "Pixel 8", Text: "it does not work", Logs: "GET https://" + answersSubAddress + "/s/" + u.SubToken + "\ndial " + answersNodeHost + " as " + slot.Uuid})
	if err != nil {
		w.t.Fatal(err)
	}
}

// addTraffic gives each node a client, traffic, a finished speed test and an automatic change,
// the own one device reports.
func (w *answersWorld) addTraffic() {
	w.t.Helper()
	ctx, now := context.Background(), w.now()
	w.exec(`INSERT INTO user_node_traffic (user_id, node_id, up, down, last_seen) SELECT $1, id, 1, 2, $2 FROM nodes`, w.user, now.Unix())
	w.exec(`INSERT INTO node_traffic_hourly (node_id, hour, up, down) SELECT id, $1, 1, 2 FROM nodes`, now.Unix()/3600)
	if err := w.st.Q.UpsertDeviceReports(ctx, db.UpsertDeviceReportsParams{Bucket: devreport.BucketOf(now), Operator: "AS8359", OperatorName: "MTS", Country: "RU", Region: "RU-MOW",
		At: now.Unix(), InboundIds: []int64{w.inbound}, Outcomes: []string{string(devreport.OK)}, Blocked: []bool{false}, Ms: []int64{40}}); err != nil {
		w.t.Fatal(err)
	}
	w.exec(`INSERT INTO traffic_hourly (user_id, hour, up, down) VALUES ($1, $2, 1, 2)`, w.user, now.Unix()/3600)
	w.exec(`INSERT INTO traffic_daily (user_id, day, up, down) VALUES ($1, $2, 1, 2)`, w.user, now.Unix()/86400)
	for _, node := range []int64{v3Node, w.far} {
		if err := w.st.Q.AddInboundEvent(ctx, db.AddInboundEventParams{InboundID: w.inbound, NodeID: node, Kind: "sni", OldValue: "www.microsoft.com", NewValue: answersNodeDomain,
			Reason: "target_down", CreatedAt: now.Unix()}); err != nil {
			w.t.Fatal(err)
		}
		if _, err := w.st.Q.AddNodeSpeedTest(ctx, db.AddNodeSpeedTestParams{NodeID: node, At: now.Unix(), PingMs: 12, Error: "dial tcp " + answersNodeHost + ":443: i/o timeout"}); err != nil {
			w.t.Fatal(err)
		}
	}
}

// addSites is where the subscriber went today; clear-traffic-detail forgets it.
func (w *answersWorld) addSites() {
	w.t.Helper()
	w.exec(`INSERT INTO user_sites (day, user_id, site, up, down) VALUES ($1, $2, 'example.org', 1, 2)`, domain.SiteDay(w.now()), w.user)
}

// addHistory is what the panel keeps of the subscriber's past: an address they came from, a
// device the admin banned, a torrent they were caught at, a request of the subscription, traffic
// given with a note.
func (w *answersWorld) addHistory() {
	w.t.Helper()
	now := w.now().Unix()
	w.exec(`INSERT INTO devices (user_id, ip, first_seen, last_seen) VALUES ($1, $2, $3, $3)`, w.user, v3OnlineIPs[0], now)
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES ($1, $2, 'x', 1)`, answersAdmin, answersAdminName)
	w.exec(`INSERT INTO device_bans (user_id, hwid, label, admin_id, banned_at) VALUES ($1, $2, $3, $4, $5)`, w.user, answersHWID+"-2", answersBanned, answersAdmin, now)
	w.exec(`INSERT INTO torrent_hits (user_id, node_id, ip, inbound, network, kind, dest, hits, at) VALUES ($1, $2, $3, 'VLESS', 'tcp', 'tracker', '192.0.2.9:6969', 1, $4)`,
		w.user, v3Node, v3OnlineIPs[0], now)
	w.exec(`INSERT INTO sub_log (user_id, at, ip, agent, app, format, outcome) VALUES ($1, $2, $3, 'Mikan/1.5.0', 'mikan', 'clash', 'served')`, w.user, now, v3OnlineIPs[0])
	w.create(fmt.Sprintf("/api/v1/users/%d/grants", w.user), map[string]any{"bytes": 1 << 30, "lifetime": "used", "note": "asked with " + answersAPIKey})
}

// addMoney is what the panel keeps of the subscriber's payments: one with a promo code, a top-up
// with a screenshot of the transfer, the balance's history here and in the sales bot before, and a
// subscription whose term ended long ago.
func (w *answersWorld) addMoney() {
	w.t.Helper()
	now := w.now().Unix()
	payment := w.insertID(`INSERT INTO payments (provider, payload, external_id, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at, applied_at)
		VALUES ('yookassa', 'p1', 'e1', $1, 'renew', $2, $3, 'Month', 10000, 'RUB', 'applied', $4, $4) RETURNING id`, answersAccount, w.user, w.tariff, now)
	w.exec(`INSERT INTO topups (tg_id, amount, currency, photo, status, created_at) VALUES ($1, 5000, 'RUB', 'file', 'pending', $2)`, answersAccount, now)
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 5000, $2)`, answersAccount, now)
	w.exec(`INSERT INTO balance_ops (tg_id, amount, kind, admin_id, note, created_at) VALUES ($1, 5000, 'adjust', $2, $3, $4)`, answersAccount, answersAdmin, "asked with "+answersAPIKey, now)
	w.exec(`INSERT INTO imported_payments (source, external_id, tg_id, kind, amount, currency, method, description, created_at)
		VALUES ('bedolaga', '1', $1, 'referral_reward', 1000, 'RUB', 'balance', $2, 1)`, answersAccount, "Комиссия 10% с пополнения "+answersStranger)
	promo := w.insertID(`INSERT INTO promo_codes (code, type, value, created_at, created_by) VALUES ('SPRING', 'percent', 10, 1, $1) RETURNING id`, answersAdmin)
	w.exec(`INSERT INTO promo_redemptions (promo_id, user_id, tg_id, payment_id, status, redeemed_at) VALUES ($1, $2, $3, $4, 'applied', $5)`, promo, w.user, answersAccount, payment, now)
	w.exec(`UPDATE users SET expires_at = 1 WHERE id = $1`, w.addUser(answersUserName+" of old"))
}

// addAdminsLists makes one of each thing the admin sorts and sells the subscriptions by.
func (w *answersWorld) addAdminsLists() {
	w.t.Helper()
	w.group = w.create("/api/v1/groups", map[string]any{"name": "VIP"})
	w.folder = w.create("/api/v1/folders", map[string]any{"name": "Work"})
	w.pool = w.create("/api/v1/pools", map[string]any{"name": "Fast"})
	w.create("/api/v1/packages", map[string]any{"name": "10 GiB", "bytes": 10 << 30, "lifetime": "used"})
	w.create("/api/v1/campaigns", map[string]any{"name": "Spring"})
	w.create("/api/v1/custom-fields", map[string]any{"key": "city", "label": "City", "kind": "text", "scope": "user", "class": "public"})
}

// addAdminsTexts makes the texts of the admin's that no addon reads: the note of a template of
// clients, a snippet and a template of a profile with a key and a server of his own.
func (w *answersWorld) addAdminsTexts() {
	w.t.Helper()
	w.create("/api/v1/user-templates", map[string]any{"name": "Office", "tariff_id": w.tariff, "note": "for the script " + answersAPIKey})
	w.template = w.create("/api/v1/user-templates", map[string]any{"name": "Branch", "tariff_id": w.tariff, "note": "for the script " + answersAPIKey})
	w.create("/api/v1/sub-snippets", map[string]any{"slug": "own", "name": "Own servers", "core": "all", "body": "# key " + w.secrets["the REALITY key"]})
	w.profile = w.create("/api/v1/sub-templates", map[string]any{"core": "mihomo", "name": "Own", "body": w.starter() + "\n# controller at " + answersNodeHost})
}

// starter is the text of the template mikan's own profile starts one from.
func (w *answersWorld) starter() string {
	w.t.Helper()
	var ready struct {
		Body string `json:"body"`
	}
	w.read("/api/v1/sub-templates/ready/mikan-clash", &ready)
	return ready.Body
}

// create makes an object as the admin and returns its id.
func (w *answersWorld) create(path string, body any) int64 {
	w.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		w.t.Fatal(err)
	}
	got := w.admin(http.MethodPost, path, string(raw))
	var made struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(got.body), &made); err != nil || got.status != http.StatusCreated || made.ID == 0 {
		w.t.Fatalf("POST %s: %d %s", path, got.status, got.body)
	}
	return made.ID
}

// read is the admin's answer of path decoded into out.
func (w *answersWorld) read(path string, out any) {
	w.t.Helper()
	got := w.admin(http.MethodGet, path, "")
	if got.status != http.StatusOK {
		w.t.Fatalf("GET %s: %d %s", path, got.status, got.body)
	}
	if err := json.Unmarshal([]byte(got.body), out); err != nil {
		w.t.Fatalf("GET %s: %v in %s", path, err, got.body)
	}
}

// everyScope is the widest grant there is, every scope over every object with every class it
// offers; without pii, the same with that class in no scope.
func everyScope(pii bool) addonauth.Grant {
	grant := addonauth.Grant{}
	for name, sc := range spec.Scopes {
		var p addonauth.Permission
		if len(sc.Objects) > 0 {
			p.Objects = []addonauth.Selector{addonauth.SelectorAll}
		}
		for _, class := range sc.OptionalFields {
			if pii || class != spec.FieldPii {
				p.Fields = append(p.Fields, addonauth.FieldClass(class))
			}
		}
		grant[name] = p
	}
	return grant
}

// grantAll gives the installation grant with budgets nothing here reaches.
func (w *answersWorld) grantAll(grant addonauth.Grant) {
	w.t.Helper()
	perms := map[string]v3store.StoredPermission{}
	for name, given := range grant {
		p := v3store.StoredPermission{Objects: given.Objects, Fields: given.Fields, Limits: map[string]int64{}}
		for _, l := range spec.Scopes[name].Limits {
			p.Limits[l.Name] = 1_000_000
		}
		perms[name] = p
	}
	create := perms[scopeUsersCreate]
	create.Lists = map[string][]int64{budgetTariffs: {w.tariff}}
	perms[scopeUsersCreate] = create
	w.grant(perms, nil)
}
