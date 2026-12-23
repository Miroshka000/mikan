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
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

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

	outboundPassword = "the outbound's password"
)

// realityKey is the server's key in the template of a REALITY inbound.
var realityKey = regexp.MustCompile(`private-key: "?([A-Za-z0-9_-]+)`)

// answersWorld is v3World with the whole panel behind it and something in every answer the
// classes of fields.yaml cut: two nodes, the panel's own leaving through the remote one, a
// subscriber with a device, traffic, reports and a history, the admin's lists and texts.
type answersWorld struct {
	*v3World
	panel    huma.API
	full     addonauth.Grant // what grantEverything gave
	far      int64           // the remote node
	tariff   int64
	user     int64
	device   int64
	inbound  int64 // the own node's, REALITY, leaving through the remote node
	report   int64
	group    int64
	folder   int64
	pool     int64 // a group of servers, with none in it
	template int64 // of clients
	profile  int64 // of a subscription, a text of the admin's own
	// secrets are what no answer to an addon may hold, by what each is.
	secrets map[string]string
}

func newAnswersWorld(t *testing.T) *answersWorld {
	t.Helper()
	w := &answersWorld{v3World: newV3World(t), secrets: map[string]string{
		"the node's API address":           answersNodeAPI,
		"the node's host":                  answersNodeHost,
		"the node's domain":                answersNodeDomain,
		"the node's IPv6":                  answersNodeIPv6,
		"the address of the subscriptions": answersSubAddress,
		"an API key":                       answersAPIKey,
		"a device's HWID":                  answersHWID,
		outboundPassword:                   answersProxyPass,
	}}
	// Official is getmikan/* of the catalog alone (§2.1, §2.5); it may hold every scope.
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	w.addNodes()
	w.wholePanel()
	w.addSubscriber()
	w.addTraffic()
	w.addHistory()
	w.addAdminsLists()
	w.addAdminsTexts()
	w.grantEverything()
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
		Subscriptions: v3store.NewSubscriptions(st.Q, w.now), Events: v3store.NewFeed(st), Chats: v3store.ClosedChats{}, Handles: v3store.NewHandles(st.Q)}, w.now)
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
	if _, err := inbounds.Create(ctx, domain.NewInbound{NodeID: far.ID, Preset: "vless_reality_vision", Port: "8443"}); err != nil {
		w.t.Fatal(err)
	}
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
	w.device = w.count(`SELECT id FROM bound_devices WHERE user_id = $1`, w.user)
	w.secrets["the subscription's token"], w.secrets["a slot's uuid"] = u.SubToken, slot.Uuid
	w.report, err = w.st.Q.AddAppReport(ctx, db.AddAppReportParams{UserID: w.user, At: w.now().Unix(), App: "mikan/1.5.0", Agent: "Mikan/1.5.0", Ip: v3OnlineIPs[0],
		Os: "Android", OsVersion: "15", Model: "Pixel 8", Text: "it does not work", Logs: "GET https://" + answersSubAddress + "/s/" + u.SubToken + "\ndial " + answersNodeHost + " as " + slot.Uuid})
	if err != nil {
		w.t.Fatal(err)
	}
}

// addTraffic gives each node a client, traffic and a finished speed test, the own one device
// reports and an automatic change.
func (w *answersWorld) addTraffic() {
	w.t.Helper()
	ctx, now := context.Background(), w.now()
	w.exec(`INSERT INTO user_node_traffic (user_id, node_id, up, down, last_seen) SELECT $1, id, 1, 2, $2 FROM nodes`, w.user, now.Unix())
	w.exec(`INSERT INTO node_traffic_hourly (node_id, hour, up, down) SELECT id, $1, 1, 2 FROM nodes`, now.Unix()/3600)
	if err := w.st.Q.UpsertDeviceReports(ctx, db.UpsertDeviceReportsParams{Bucket: devreport.BucketOf(now), Operator: "AS8359", OperatorName: "MTS", Country: "RU", Region: "RU-MOW",
		At: now.Unix(), InboundIds: []int64{w.inbound}, Outcomes: []string{string(devreport.OK)}, Blocked: []bool{false}, Ms: []int64{40}}); err != nil {
		w.t.Fatal(err)
	}
	if err := w.st.Q.AddInboundEvent(ctx, db.AddInboundEventParams{InboundID: w.inbound, NodeID: v3Node, Kind: "sni", OldValue: "www.microsoft.com", NewValue: answersNodeDomain,
		Reason: "target_down", CreatedAt: now.Unix()}); err != nil {
		w.t.Fatal(err)
	}
	for _, node := range []int64{v3Node, w.far} {
		if _, err := w.st.Q.AddNodeSpeedTest(ctx, db.AddNodeSpeedTestParams{NodeID: node, At: now.Unix(), PingMs: 12, Error: "dial tcp " + answersNodeHost + ":443: i/o timeout"}); err != nil {
			w.t.Fatal(err)
		}
	}
}

// addHistory is what the panel keeps of the subscriber's past: an address they came from, a
// device the admin banned, a torrent they were caught at, traffic given with a note.
func (w *answersWorld) addHistory() {
	w.t.Helper()
	now := w.now().Unix()
	w.exec(`INSERT INTO devices (user_id, ip, first_seen, last_seen) VALUES ($1, $2, $3, $3)`, w.user, v3OnlineIPs[0], now)
	w.exec(`INSERT INTO device_bans (user_id, hwid, label, banned_at) VALUES ($1, $2, 'Tablet', $3)`, w.user, answersHWID+"-2", now)
	w.exec(`INSERT INTO torrent_hits (user_id, node_id, ip, inbound, network, kind, dest, hits, at) VALUES ($1, $2, $3, 'VLESS', 'tcp', 'tracker', '192.0.2.9:6969', 1, $4)`,
		w.user, v3Node, v3OnlineIPs[0], now)
	w.create(fmt.Sprintf("/api/v1/users/%d/grants", w.user), map[string]any{"bytes": 1 << 30, "lifetime": "used", "note": "asked with " + answersAPIKey})
}

// addAdminsLists makes one of each thing the admin sorts and sells the subscriptions by.
func (w *answersWorld) addAdminsLists() {
	w.t.Helper()
	w.group = w.create("/api/v1/groups", map[string]any{"name": "VIP"})
	w.folder = w.create("/api/v1/folders", map[string]any{"name": "Work"})
	w.pool = w.create("/api/v1/pools", map[string]any{"name": "Fast"})
	w.create("/api/v1/packages", map[string]any{"name": "10 GiB", "bytes": 10 << 30, "lifetime": "used"})
	w.create("/api/v1/campaigns", map[string]any{"name": "Spring"})
	w.create("/api/v1/custom-fields", map[string]any{"key": "city", "label": "City", "kind": "text", "scope": "user"})
}

// addAdminsTexts makes the texts of the admin's that no addon reads: the note of a template of
// clients, a snippet and a template of a profile with a key and a server of his own.
func (w *answersWorld) addAdminsTexts() {
	w.t.Helper()
	w.template = w.create("/api/v1/user-templates", map[string]any{"name": "Office", "tariff_id": w.tariff, "note": "for the script " + answersAPIKey})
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

// grantEverything is the widest grant there is: every scope over every object with every class it
// offers and budgets nothing here reaches.
func (w *answersWorld) grantEverything() {
	w.t.Helper()
	perms := map[string]v3store.StoredPermission{}
	w.full = addonauth.Grant{}
	for name, sc := range spec.Scopes {
		p := v3store.StoredPermission{Limits: map[string]int64{}}
		if len(sc.Objects) > 0 {
			p.Objects = []addonauth.Selector{addonauth.SelectorAll}
		}
		for _, class := range sc.OptionalFields {
			p.Fields = append(p.Fields, addonauth.FieldClass(class))
		}
		for _, l := range sc.Limits {
			p.Limits[l.Name] = 1_000_000
		}
		perms[name] = p
		w.full[name] = addonauth.Permission{Objects: p.Objects, Fields: p.Fields}
	}
	create := perms[scopeUsersCreate]
	create.Lists = map[string][]int64{budgetTariffs: {w.tariff}}
	perms[scopeUsersCreate] = create
	w.grant(perms, nil)
}
