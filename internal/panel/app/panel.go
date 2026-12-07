package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"mikan/internal/hostchan"
	"mikan/internal/logbuf"
	"mikan/internal/nodetls"
	"mikan/internal/pace"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/addons"
	addonpages "mikan/internal/panel/addons/pages"
	"mikan/internal/panel/addons/panelapi"
	"mikan/internal/panel/api"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/autotune"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/geo"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/panel/ipgeo"
	"mikan/internal/panel/model"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/nodeupdate"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/reach"
	"mikan/internal/panel/selfaddr"
	"mikan/internal/panel/server"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/subsrc"
	"mikan/internal/panel/support"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbackup"
	"mikan/internal/panel/tlscert"
	"mikan/internal/panel/updates"
	"mikan/internal/panel/warp"
	"mikan/internal/panel/webhooks"
	submodel "mikan/internal/sub/model"
)

// Panel is the fully wired HTTP side of the panel, without the listener.
type Panel struct {
	Handler  http.Handler
	Settings *settings.Settings
	// reload is what Run reads the paths and the language with every five seconds.
	reload *settings.Settings
	Nodes  *nodesync.Manager
	Tuner  *autotune.Tuner // nil without nodes
	// NodeUpdates updates the remote nodes to the panel's version; nil without nodes.
	NodeUpdates *nodeupdate.Service
	// Gateway is the panel's side of Telegram: the token, polling, Stars, the alerts' way
	// out; Telegram is the admin's setup of the bot, its notices and broadcasts on top of it.
	Gateway  *tgate.Gateway
	Telegram *botpanel.Panel
	Billing  *billing.Service
	Updates  *updates.Checker
	Alerts   *infraalerts.Monitor
	Backups  *tgbackup.Service
	Importer *panelimport.Importer
	// Webhooks sends the events to the addresses the admin names.
	Webhooks *webhooks.Service
	// Support keeps the support access grants; the operator's terminal hooks into it.
	Support   *support.Service
	Addons    *addons.Manager
	AddonsAPI *panelapi.Server
	lists     *filters.Lists // the ingress filter's lists of scanners: Run downloads them
	geoBases  *geo.Manager   // the routing's geo bases: Run downloads them; nil without DataDir
	server    *server.Server
	subs      *subsrc.Handler // the subscriptions: Run keeps the version its apps wait on
	address   *addressFollower
	selfAddr  *selfaddr.Watcher
	spa       *server.SPA
	subPage   *server.SPA
	sessions  *auth.Sessions
	st        *store.Store
	devices   *domain.Devices
	users     *domain.Users // the housekeeping moves their lifecycle on (maintain)
	ipLimit   *auth.Limiter
	userLimit *auth.Limiter
	now       func() time.Time
	log       *slog.Logger
}

type Options struct {
	Version    string
	Web        fs.FS
	TrustProxy bool
	// SupportOff turns support access off whatever the setting says (MIKAN_SUPPORT_ACCESS=off).
	SupportOff bool
	// SupportBot is the support bot a support access is opened for; nil: none can be opened.
	SupportBot support.Bot
	Log        *slog.Logger
	Now        func() time.Time
	// Connect reaches a node; nil when the panel runs without nodes (tests, UI development).
	Connect nodesync.Connect
	// TLS picks the certificate of a node's protocols on TLS and the pin links carry for
	// it; nil leaves links unpinned (tests).
	TLS *NodeTLS
	// NodesACME orders the remote nodes' public certificates; nil in development.
	NodesACME *acme.Nodes
	// PanelCert is the client certificate remote nodes pin; join keys carry its hash.
	PanelCert func() (nodetls.Pair, error)
	// NodeCerts keeps the nodes' own certificates; nil: nodes have none.
	NodeCerts *tlscert.NodeStore
	// Certs manages the panel's public certificate; nil in development.
	Certs *acme.Manager
	// Autotune are the automatic moves' timings; zero means autotune.DefaultOptions.
	Autotune autotune.Options
	// TelegramAPI is the Bot API; "" is Telegram's.
	TelegramAPI string
	// SubPort moves the subscription port (0: none) and SubPortError says why the saved
	// one is not served; nil where the panel runs no server (tests, the CLI).
	SubPort      func(port int) error
	SubPortError func() string
	// SubDomain serves a new subscription domain; SubCerts is its certificate. nil where
	// the panel runs no server, and in development.
	SubDomain func(name string)
	SubCerts  *acme.Manager
	// Formers keeps the names the panel answered at before working, Names serves the
	// certificates by the name clients ask for. nil where the panel runs no server; Formers
	// nil in development too.
	Formers *acme.Formers
	Names   *tlscert.BySNI
	// SelfAddr looks at the server's address now and then and saves the one that leads to
	// the panel; nil: not looked at (development, tests).
	SelfAddr *selfaddr.Watcher
	// DataDir is where the host updater and the panel meet (update/); "" turns that off.
	DataDir string
	// Releases finds the release to update to; nil never checks.
	Releases updates.Source
	// WarpAPI is Cloudflare's WARP client API; "" is the real one.
	WarpAPI string
	// AddonsCatalog is the marketplace's signed catalog; "" is the real one.
	AddonsCatalog string
	// AddonsCommunity is the registry of community addons; "" is the real one.
	AddonsCommunity string
	// Dev is the panel running for development: addon sources may be read over plain http
	// from 127.0.0.1.
	Dev bool
	// DNS checks new domains against public DNS; nil leaves them unchecked.
	DNS *dnscheck.Checker
	// HSTS says whether browsers are told to keep to HTTPS: for a panel that serves TLS
	// itself, while its certificate is trusted (see server.SetHSTS). nil: never.
	HSTS func() bool
	// Resolve looks up the names the panel is told to dial (REALITY targets); nil is the
	// system's resolver, tests set their own.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Reach checks ports from Russia (Globalping); nil: the check is not offered (tests).
	Reach *reach.Client
	// Geo asks the geo bases where an address is; nil: the check is not offered (tests).
	Geo *ipgeo.Client
	// Logs holds the last lines of the panel's log for the Diagnostics page; nil: none.
	Logs *logbuf.Buffer
}

type noChanges struct{}

func (noChanges) PoliciesChanged() {}
func (noChanges) SlotsChanged()    {}

// NewPanel wires the panel: its services, the API's dependencies, the subscriptions and the
// server, one subsystem after another.
func NewPanel(st *store.Store, o Options) (*Panel, error) {
	w := newWiring(st, o)
	w.support()
	w.nodes()
	w.users()
	w.inbounds()
	w.domain()
	w.certs()
	w.addons()
	w.billing()
	w.telegram()
	w.upkeep()
	w.importer()
	w.subPreviews()
	w.address()
	apiHandler, _, err := api.New(w.deps)
	if err != nil {
		return nil, err
	}
	if err := w.subscriptions(); err != nil {
		return nil, err
	}
	w.server(apiHandler)
	return w.p, nil
}

// wiring is what NewPanel's steps share: the panel made so far and the API's dependencies.
type wiring struct {
	p       *Panel
	st      *store.Store
	o       Options
	set     *settings.Settings
	pool    *domain.Pool
	hub     *events.Hub
	changes domain.Changes
	deps    api.Deps
	// subBase is the subscriptions' address, panelSubBase the one on the panel's own port.
	subBase, panelSubBase func(ctx context.Context) string
	promos                *promo.Service
	addonPages            *addonpages.Pages
	// subHandler is made last: the previews reach it once it is there.
	subHandler *subsrc.Handler
}

func newWiring(st *store.Store, o Options) *wiring {
	set := settings.New(st.Q)
	p := &Panel{
		Settings:  set,
		reload:    settings.Cached(st.Q, loopSettingsTTL),
		sessions:  auth.NewSessions(st.Q, o.Now, o.Log),
		ipLimit:   auth.NewLimiter(10, 10*time.Minute, 15*time.Minute, 24*time.Hour),
		userLimit: auth.NewLimiter(30, 10*time.Minute, 15*time.Minute, 24*time.Hour),
		now:       o.Now,
		log:       o.Log,
	}
	pool := domain.NewPool(st, o.Now)
	return &wiring{
		p: p, st: st, o: o, set: set, pool: pool,
		// The feed of events for addons: what changes users, devices, nodes and payments is
		// written in its own transaction, and the hub wakes the addons reading it.
		hub:     events.NewHub(),
		changes: noChanges{},
		deps: api.Deps{
			Version: o.Version, Store: st, Settings: set, Sessions: p.sessions,
			IPLimit: p.ipLimit, UserLimit: p.userLimit, TOTP: auth.NewTOTPGuard(),
			TrustProxy: o.TrustProxy, Log: o.Log, Now: o.Now, Pool: pool,
		},
		subBase:      subBaseOf(set, set.SubEndpoint),
		panelSubBase: subBaseOf(set, set.PanelSubEndpoint),
	}
}

// subBaseOf is the subscriptions' address at the endpoint end gives, with their secret path;
// "" while there is none.
func subBaseOf(set *settings.Settings, end func(context.Context) (settings.Endpoint, error)) func(ctx context.Context) string {
	return func(ctx context.Context) string {
		ep, err := end(ctx)
		if err != nil || ep.URL() == "" {
			return ""
		}
		paths, err := set.Paths(ctx)
		if err != nil {
			return ""
		}
		return ep.URL() + "/" + paths.Sub
	}
}

// support wires the support access: off whatever the setting says with SupportOff.
func (w *wiring) support() {
	o, set := w.o, w.set
	w.p.Support = support.New(w.st, o.Now, o.Log)
	w.p.Support.SetSwitch(func(ctx context.Context) (string, error) {
		if o.SupportOff {
			return support.OffEnv, nil
		}
		on, err := set.On(ctx, settings.SupportAccess)
		if err != nil || on {
			return "", err
		}
		return support.OffSetting, nil
	})
	w.p.Support.SetBot(o.SupportBot)
	w.deps.Support = w.p.Support
}

// nodes wires the nodes' syncer, their updates and the automatic moves, when the panel runs
// nodes (Connect): the syncer is then what the changes are told to.
func (w *wiring) nodes() {
	o, p := w.o, w.p
	if o.Connect == nil {
		return
	}
	p.Nodes = nodesync.NewManager(w.st, w.set, w.pool, o.Connect, o.Log, o.Now)
	p.Nodes.SetEvents(w.hub)
	w.changes = p.Nodes
	w.deps.Online = p.Nodes.Online
	w.deps.NodeOnline = p.Nodes.OnlineByNode
	w.deps.ResetSlots = p.Nodes.ResetSlots
	w.deps.Nodes = p.Nodes
	p.NodeUpdates = nodeupdate.New(w.st, w.set, p.Nodes, o.Version, o.Log, o.Now)
	w.deps.NodeUpdates = p.NodeUpdates
	tune := o.Autotune
	if tune == (autotune.Options{}) {
		tune = autotune.DefaultOptions()
	}
	p.Tuner = autotune.New(w.st, w.set, p.Nodes, p.Nodes, o.Log, o.Now, tune)
	w.deps.Tuner = p.Tuner
}

// users wires the users and what the subscriptions' port and domain hang on.
func (w *wiring) users() {
	o, deps := w.o, &w.deps
	deps.PanelCert = o.PanelCert
	deps.SubPort, deps.SubPortError = o.SubPort, o.SubPortError
	deps.SubDomain = o.SubDomain
	if o.SubCerts != nil {
		deps.SubCerts = o.SubCerts
	}
	deps.Changes = w.changes
	deps.Users = domain.NewUsers(w.st, w.pool, w.changes, o.Now)
	deps.Users.SetEvents(w.hub)
}

// inbounds wires the inbounds' rules: the nodes try a new listener before it is saved, when
// the panel runs them.
func (w *wiring) inbounds() {
	o, p, deps := w.o, w.p, &w.deps
	var dryRun domain.DryRun
	if p.Nodes != nil {
		dryRun = p.Nodes
	}
	deps.Inbounds = domain.NewInbounds(w.st, dryRun, o.Now)
	if p.Nodes != nil {
		// A relay made for a new exit keeps off the ports other programs hold on its server.
		deps.Inbounds.SetHostLookup(p.Nodes.HostPorts)
		// A new inbound shares a name behind the router only on a node new enough to tell them apart.
		deps.Inbounds.SetByKeyLookup(p.Nodes.MayRouteByKey)
	}
	// A REALITY target given by name is looked up when it is saved: the node dials it past the
	// rules that fence its users in.
	deps.Resolve = o.Resolve
	if deps.Resolve == nil {
		deps.Resolve = domain.SystemResolve
	}
	deps.Inbounds.SetResolver(deps.Resolve)
}

// domain wires the ingress lists, the routing, the devices and the rest of the business rules.
func (w *wiring) domain() {
	o, p, deps := w.o, w.p, &w.deps
	// The panel alone downloads the ingress lists; the nodes get their networks with their
	// state, so a new download is a change of it.
	p.lists = filters.NewLists(filters.ListsDeps{Store: w.st, Changed: w.changes.SlotsChanged, Resolve: deps.Resolve, Log: o.Log, Now: o.Now, Version: o.Version})
	deps.IngressLists = p.lists
	deps.Routing = p.newRouting(w.st, w.set, o, deps.Resolve, w.changes.SlotsChanged)
	deps.RoutingGeo = p.geoBases
	deps.Devices = domain.NewDevices(w.st, w.pool, w.changes, o.Now)
	deps.Devices.SetEvents(w.hub)
	p.st, p.devices, p.users = w.st, deps.Devices, deps.Users
	deps.Packages = domain.NewPackages(w.st, o.Now)
	deps.Campaigns = domain.NewCampaigns(w.st, o.Now)
	deps.Balancer = domain.NewBalancer(w.st, o.Now, o.Log)
}

// certs wires the certificates: the panel's, the nodes' and their checks.
func (w *wiring) certs() {
	o, p, deps := w.o, w.p, &w.deps
	if o.Certs != nil {
		deps.Cert, deps.RenewCert, deps.RenewCertNow = o.Certs.Status, o.Certs.Renew, o.Certs.RenewNow
		deps.SetCert, deps.ClearCert = o.Certs.SetCustom, o.Certs.ClearCustom
	}
	if o.NodesACME != nil {
		deps.RenewNodeCert, deps.WakeNodeCerts = o.NodesACME.Renew, o.NodesACME.Wake
	}
	if o.TLS != nil {
		deps.NodeTLS = nodeTLSView(o.TLS, p.Nodes, o.NodesACME, o.Now)
		if o.Certs != nil {
			dns := o.DNS
			if dns == nil {
				dns = dnscheck.New()
			}
			deps.CheckCerts = checkCerts(w.st, w.set, o.Certs, o.SubCerts, o.TLS, p.Nodes, o.NodesACME, dns)
		}
	}
	deps.NodeCerts = o.NodeCerts
	deps.ForgetNode = forgetNodeFiles(o)
}

// addons wires the addons with their pages, the webhooks and the host's channel.
func (w *wiring) addons() {
	o, p, deps := w.o, w.p, &w.deps
	p.Addons = addons.New(o.DataDir, o.AddonsCatalog, o.Version, o.Log, o.Now)
	if o.AddonsCommunity != "" {
		p.Addons.SetCommunityURL(o.AddonsCommunity)
	}
	p.Addons.SetDev(o.Dev)
	deps.Addons = p.Addons
	w.addonPages = addonpages.New(addonpages.Deps{Addons: p.Addons, Store: w.st.Q, Log: o.Log, Now: o.Now})
	deps.Pages = w.addonPages
	p.Webhooks = webhooks.New(webhooks.Deps{Store: w.st, Hub: w.hub, Log: o.Log, Now: o.Now, Version: o.Version})
	deps.Webhooks = p.Webhooks
	deps.DNS = o.DNS
	deps.Reach, deps.Geo = o.Reach, o.Geo
	deps.DataDir = o.DataDir
	deps.Logs, deps.Host = o.Logs, hostchan.New(o.DataDir)
}

// billing wires the sales with the promo codes.
func (w *wiring) billing() {
	o, p, deps := w.o, w.p, &w.deps
	w.promos = promo.New(w.st, o.Now)
	w.promos.Changed = deps.Users.Changed
	p.Billing = billing.New(billing.Deps{Store: w.st, Settings: w.set, Users: deps.Users, Log: o.Log, Now: o.Now, TrustProxy: o.TrustProxy,
		MaxLinks: model.MaxLinks,
		Addons:   deps.Addons, SubBase: w.panelSubBase, CheckoutBase: w.subBase, Promo: w.promos, Events: w.hub,
		TopupWaiting: func(ctx context.Context, t db.Topup) { p.tellAdminOfTopup(ctx, t) }})
	deps.Billing, deps.SubBase = p.Billing, w.subBase
}

// telegram wires the gateway to Telegram, the API for addons with the bot's backend, and the
// admin's side of the bot.
func (w *wiring) telegram() {
	o, p, deps, st, hub := w.o, w.p, &w.deps, w.st, w.hub
	// The bot may reach Telegram through a node when the panel's server cannot.
	var tunnel func(ctx context.Context, nodeID int64, addr string) (net.Conn, error)
	if p.Nodes != nil {
		tunnel = p.Nodes.Tunnel
	}
	p.Gateway = tgate.New(tgate.Deps{Store: st, Settings: w.set, API: o.TelegramAPI, Log: o.Log, Now: o.Now, Billing: p.Billing, Tunnel: tunnel})
	// The bot's screens, which run as an addon, see the panel through the Panel API: Local
	// answers their calls (botpanel.RPCHandler).
	backend := &botpanel.Local{Store: st, Settings: w.set, Binder: deps.Devices, Users: deps.Users, Billing: p.Billing, Gateway: p.Gateway, SubBase: w.subBase, Now: o.Now,
		// Telegram apps refuse a Mini App on a self-signed certificate.
		MiniApp: func() bool { return o.Certs != nil && o.Certs.Trusted() }}
	// The panel's API for addons, with the Bot API proxy over the gateway for the addon that
	// holds the bot.
	p.AddonsAPI = panelapi.New(panelapi.Deps{Addons: p.Addons, Store: st, Hub: hub, Log: o.Log, Now: o.Now,
		Telegram: p.Gateway, Settings: w.set, SubBase: w.subBase, Bot: botpanel.RPCHandler(backend), Users: deps.Users,
		Inbounds: deps.Inbounds, Changes: deps.Changes, NodeState: nodeState(p.Nodes)})
	// What the bot says comes from the bot addon (the official one is installed by itself,
	// botaddon.go): the panel tells it through events, and keeps the broadcasts and the
	// previews of the admin's texts.
	emit := func(ctx context.Context, typ string, userID, tgID int64, data any, dedupe string) error {
		err := st.Tx(ctx, func(q *db.Queries) error { return feed.Emit(ctx, q, o.Now(), typ, userID, tgID, data, dedupe) })
		if err == nil {
			hub.Kick()
		}
		return err
	}
	p.Telegram = botpanel.New(botpanel.Deps{Backend: backend, Outbox: p.Gateway.Outbox, Emit: emit, Log: o.Log, Now: o.Now})
	// The updates wait in the buffer for the addon that holds the bot.
	p.Gateway.SetHandler(p.AddonsAPI.BotSlot())
	deps.Telegram, deps.Gateway = p.Telegram, p.Gateway
	p.Support.SetNotifier(p.tellAdminOfSupport)
	p.Billing.SetTelegram(p.Gateway)
}

// upkeep wires the panel's updates, the infrastructure alerts, the backups and WARP.
func (w *wiring) upkeep() {
	o, p, deps, set := w.o, w.p, &w.deps, w.set
	p.Updates = updates.New(o.DataDir, o.Version, o.Releases, o.Log, o.Now)
	deps.Updates = p.Updates
	var certStatus infraalerts.CertificateSource
	if o.Certs != nil {
		certStatus = o.Certs.Status
	}
	p.Alerts = infraalerts.New(w.st, settings.Cached(w.st.Q, loopSettingsTTL), p.Nodes, p.Tuner, certStatus, p.Updates, p.Gateway, o.Log, o.Now)
	if p.NodeUpdates != nil {
		p.Alerts.WatchNodeUpdates(p.NodeUpdates)
	}
	// The server's name in a backup's file name: its domain, else its address.
	serverName := func(ctx context.Context) string {
		if d, err := set.String(ctx, settings.KeyDomain); err == nil && d != "" {
			return d
		}
		h, _ := set.String(ctx, settings.KeyPublicHost)
		return h
	}
	p.Backups = tgbackup.New(selfDump, set, p.Gateway, o.DataDir, serverName, o.Now, o.Log)
	deps.Backups = p.Backups
	deps.Warp = warp.Client{API: o.WarpAPI}
}

// importer wires the import from other panels.
func (w *wiring) importer() {
	o, set := w.o, w.set
	importer := panelimport.NewImporter(w.st, w.deps.Users, nil, o.Now, o.Log)
	// The old links are checked as the panel the users came from signs them.
	importer.Done = func(ctx context.Context, kind panelimport.Kind) {
		// Only the panels whose links need the secret; Remnawave's are looked up as they are.
		if kind != panelimport.Marzban && kind != panelimport.PasarGuard {
			return
		}
		if err := settings.Set(ctx, set, settings.KeyLegacySubKind, string(kind)); err != nil {
			o.Log.Warn("import: the old links' kind is not saved", "err", err)
		}
	}
	// A sales bot's balances go into the accounts' balance, in its currency.
	importer.Balance = func(ctx context.Context, q *db.Queries) (model.BalanceConfig, error) {
		c, err := billing.LoadConfig(ctx, settings.New(q))
		return model.BalanceConfig(c.Balance), err
	}
	w.deps.Importer = importer
	w.p.Importer = importer
}

// subPreviews wires the API's previews to the subscriptions' handler, which comes later: they
// reach it once it is there.
func (w *wiring) subPreviews() {
	deps := &w.deps
	deps.RoutesPreview = func(ctx context.Context, req subsrc.PreviewRequest) (subsrc.Preview, error) {
		return w.subHandler.Preview(ctx, req)
	}
	deps.CheckTemplate = func(ctx context.Context, core submodel.Core, src string) error {
		return w.subHandler.CheckTemplate(ctx, core, src)
	}
	deps.TemplatePreview = func(ctx context.Context, req subsrc.TemplatePreview) (subsrc.Preview, error) {
		return w.subHandler.PreviewTemplate(ctx, req)
	}
	deps.HappLink = func(ctx context.Context, u db.User) (string, error) { return w.subHandler.HappLink(ctx, u) }
	deps.ServerNames = func(ctx context.Context) (map[int64]string, error) { return w.subHandler.ServerNames(ctx) }
	deps.SubPreview = func(ctx context.Context, u db.User, in subsrc.PreviewInput) (subsrc.UserPreview, error) {
		return w.subHandler.PreviewUser(ctx, u, in)
	}
}

// address wires what hangs on the panel's address: it follows the address, whoever changed it.
func (w *wiring) address() {
	o, p, deps := w.o, w.p, &w.deps
	p.address = &addressFollower{set: w.set, formers: o.Formers, certs: o.Certs, subCerts: o.SubCerts, names: o.Names, nodes: p.Nodes,
		inbounds: deps.Inbounds, gateway: p.Gateway, log: o.Log, now: o.Now}
	deps.AddressChanged = func(ctx context.Context) {
		if err := p.address.Check(ctx); err != nil {
			o.Log.Warn("address: not followed", "err", err)
		}
	}
	if o.Certs != nil {
		deps.StageCert = o.Certs.Stage
	}
	if o.SubCerts != nil {
		deps.StageSubCert = o.SubCerts.Stage
	}
	if o.Formers != nil {
		deps.Formers = o.Formers.Status
		o.Formers.OnDrop(p.address.formerDropped)
	}
	if o.SelfAddr != nil {
		p.selfAddr = o.SelfAddr
		o.SelfAddr.Moved = p.addressMoved
		deps.AddressCheck = o.SelfAddr.Status
	}
	deps.FormerRemoved = func(ctx context.Context, name string) {
		if o.Formers != nil {
			o.Formers.Reconcile(ctx, false)
		}
		p.address.formerDropped(ctx, name)
	}
}

// subscriptions makes the web bundle's pages and the subscriptions' handler.
func (w *wiring) subscriptions() error {
	o, p, deps := w.o, w.p, &w.deps
	var err error
	p.spa, err = server.NewSPA(o.Web, "index.html")
	if err != nil {
		return fmt.Errorf("web bundle: %w", err)
	}
	var subPageHandler http.Handler
	if sp, err := server.NewSPA(o.Web, "sub.html"); err == nil {
		p.subPage, subPageHandler = sp, sp
	}
	pages := subpage.NewService(w.st.Q)
	subHandler := subsrc.NewHandler(w.st, w.subConfig(pages), subPageHandler, o.Now, deps.Devices, o.TrustProxy)
	w.subHandler = subHandler
	subHandler.SetBalancer(deps.Balancer)
	subHandler.SetLogger(o.Log)
	subHandler.SetTelegram(p.Gateway)
	subHandler.SetReissuer(deps.Users)
	subHandler.SetShop(p.Billing)
	subHandler.SetPromo(w.promos)
	subHandler.SetPages(pages)
	subHandler.SetReportNotice(p.tellAdminOfReport)
	p.subs = subHandler
	// What the mikan apps report of their servers: the nodes' view and the automatic moves
	// read it from the database (device_reports).
	subHandler.SetReports(devreport.New(w.st, o.Now))
	return nil
}

// subConfig is the subscriptions' config. A subscription is fetched by every app of every
// user every hour or so, and building its config reads some twenty settings and every node
// and takes a node's certificate from disk. It is kept for a few seconds, and dropped at once
// when this process changes a setting, a node or a node's certificate, or anyone changes what
// the clients connect to (the connections' version moved).
func (w *wiring) subConfig(pages *subpage.Service) func(ctx context.Context) (subsrc.Config, error) {
	o, p := w.o, w.p
	cfgDeps := subsrc.ConfigDeps{Settings: w.set, Q: w.st.Q, Pages: pages, Log: o.Log, Now: o.Now, SubBase: w.subBase}
	if p.Nodes != nil {
		cfgDeps.Nodes = subNodes{p.Nodes}
	}
	if o.TLS != nil {
		cfgDeps.TLS = tlsPins{o.TLS}
	}
	buildSubCfg := func(ctx context.Context) (subsrc.Config, error) { return subsrc.LoadConfig(ctx, cfgDeps) }
	cache := &configCache{now: o.Now, gen: func() uint64 {
		g := settings.Generation()
		if p.Nodes != nil {
			g += p.Nodes.Generation()
		}
		if o.NodeCerts != nil {
			g += o.NodeCerts.Generation()
		}
		return g
	}, version: w.st.Q.GetSubConnVersion}
	return func(ctx context.Context) (subsrc.Config, error) { return cache.get(ctx, buildSubCfg) }
}

// server makes the server: the admin's API and pages, the subscriptions, the site strangers
// see, the nodes' hello and the address probe.
func (w *wiring) server(apiHandler http.Handler) {
	o, p, set, st := w.o, w.p, w.set, w.st
	adminMux := http.NewServeMux()
	adminMux.Handle("/api/", apiHandler)
	adminMux.Handle(addonpages.Prefix, w.addonPages)
	// What a browser installs the panel as (Settings → General → App on this device).
	adminMux.Handle("/manifest.webmanifest", server.Manifest(func(ctx context.Context) (server.ManifestInfo, error) {
		name, err := set.String(ctx, settings.KeyPanelAppName)
		if err != nil {
			return server.ManifestInfo{}, err
		}
		brand, err := set.String(ctx, settings.KeyBrand)
		if err != nil {
			return server.ManifestInfo{}, err
		}
		lang, err := set.Lang(ctx)
		return server.ManifestInfo{Name: server.AppName(name, brand), Lang: lang}, err
	}))
	adminMux.Handle("/", p.spa)
	p.server = server.New(adminMux, w.subHandler)
	p.server.SetSubscriptionRelay(api.SubscriptionRelay(w.deps, w.subHandler))
	p.server.SetLegacy(w.subHandler.Legacy())
	if o.DataDir != "" {
		set := settings.New(st.Q)
		p.server.SetSite(server.OwnSite(filepath.Join(o.DataDir, "www"), settingsCached(func(ctx context.Context) (string, error) {
			return set.String(ctx, settings.KeySiteTemplate)
		})))
	}
	p.server.SetHSTS(o.HSTS)
	if p.Nodes != nil && o.PanelCert != nil {
		p.server.SetHello(nodeHello(st, p.Nodes, o, p.nodeMoved).Serve)
	}
	if p.selfAddr != nil {
		p.server.SetSelf(p.selfAddr.Prober.Serve)
	}
	p.Handler = p.server
}

// SubOnly is what the subscription port serves: the subscription path alone.
func (p *Panel) SubOnly() http.Handler { return p.server.SubOnly() }

// loopSettingsTTL is how long the loops that read settings every few seconds (Run's reload,
// the infrastructure alerts) keep a value: what this process writes is seen at once, what
// the CLI writes within this.
const loopSettingsTTL = 15 * time.Second

// Apply loads the secret paths into the router and the default language into the pages.
func (p *Panel) Apply(ctx context.Context) (settings.Paths, error) {
	paths, err := p.reload.Paths(ctx)
	if err != nil {
		return paths, err
	}
	lang, err := p.reload.Lang(ctx)
	if err != nil {
		return paths, err
	}
	p.server.SetPaths(paths)
	p.spa.SetPrefix(paths.Admin)
	p.spa.SetLang(lang)
	if p.subPage != nil {
		p.subPage.SetPrefix(paths.Sub)
		p.subPage.SetLang(lang)
	}
	return paths, nil
}

// Run keeps paths and the language in sync with the DB (the CLI and the settings page
// edit them), drives the node syncer and cleans up expired state. It returns once ctx is
// done and every one of its workers has stopped: the caller closes the database after it.
func (p *Panel) Run(ctx context.Context) {
	// The host reads the switch and the channel from a file; the settings are what the
	// admin chose. The channel is the panel's own check's too.
	auto, err := p.Settings.On(ctx, settings.AutoUpdate)
	channel, cerr := p.Settings.UpdateChannel(ctx)
	if err = errors.Join(err, cerr); err == nil {
		if err := p.Updates.SetPolicy(updates.Policy{Auto: auto, Channel: channel}); err != nil && !errors.Is(err, updates.ErrUnavailable) {
			p.log.Error("update policy", "err", err)
		}
	} else {
		p.log.Error("update policy", "err", err)
	}
	var workers []func(context.Context)
	if p.Nodes != nil {
		// The ingress lists are downloaded for the nodes alone.
		workers = append(workers, p.Nodes.Run, p.lists.Run)
	}
	if p.Tuner != nil {
		workers = append(workers, p.Tuner.Run)
	}
	if p.geoBases != nil {
		workers = append(workers, p.geoBases.Run)
	}
	if p.NodeUpdates != nil {
		workers = append(workers, p.NodeUpdates.Run)
	}
	if p.selfAddr != nil {
		workers = append(workers, p.selfAddr.Run)
	}
	workers = append(workers, p.address.Run, p.Gateway.Run, p.Telegram.Run, p.Billing.Run, p.AddonsAPI.Run, p.AddonsAPI.RunPush, p.Webhooks.Run, (&botAddon{p: p}).Run, p.Updates.Run, p.Alerts.Run, p.Backups.Run, p.Importer.Run,
		p.subs.RunAppWatch,
		func(ctx context.Context) {
			pace.Tick(ctx, 5*time.Second, func(ctx context.Context) {
				if _, err := p.Apply(ctx); err != nil {
					p.log.Error("reload settings", "err", err)
				}
			})
		},
		// A support grant whose time ran out is written to the journal and the admin is told
		// within the half minute, not when the next request meets it.
		func(ctx context.Context) {
			pace.Tick(ctx, 30*time.Second, func(ctx context.Context) {
				if err := p.Support.Sweep(ctx); err != nil {
					p.log.Error("support sweep", "err", err)
				}
			})
		},
		func(ctx context.Context) {
			// The housekeeping runs at start too: a term that ends within ten minutes of a
			// restart must find its next tariff (domain.SwitchAhead), not the first tick.
			p.maintain(ctx)
			pace.Tick(ctx, 10*time.Minute, func(ctx context.Context) {
				if err := p.sessions.Cleanup(ctx); err != nil {
					p.log.Error("session cleanup", "err", err)
				}
				p.ipLimit.Sweep(p.now())
				p.userLimit.Sweep(p.now())
				p.maintain(ctx)
			})
		})
	runAll(ctx, workers...)
}

// runAll runs the workers until ctx is done and waits for every one to return, so that
// nothing is still using what the caller shuts down after it (the database).
func runAll(ctx context.Context, workers ...func(context.Context)) {
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Go(func() { w(ctx) })
	}
	wg.Wait()
}

// configCacheTTL: the longest a changed setting is not seen, when the change was made by
// another process (the server CLI); this process's own changes drop the cache at once.
const configCacheTTL = 10 * time.Second

// configCache keeps the subscription's config between requests. Errors are not kept.
type configCache struct {
	now func() time.Time
	gen func() uint64
	// version reads the connections' version (sub_conn_version), whoever moved it: a config
	// built before it moved is built again, so that a profile and the version it goes out with
	// (serve.Config.ConnVersion) agree. nil: not looked at.
	version func(ctx context.Context) (int64, error)

	mu  sync.Mutex
	at  time.Time
	g   uint64
	cfg subsrc.Config
	ok  bool
}

func (c *configCache) get(ctx context.Context, build func(context.Context) (subsrc.Config, error)) (subsrc.Config, error) {
	// Read before the lock: one request's database must not hold up the others' cached config.
	var version int64
	if c.version != nil {
		var err error
		if version, err = c.version(ctx); err != nil {
			return subsrc.Config{}, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now, g := c.now(), c.gen()
	// A version older than the kept config's was read before a move the config has seen: it
	// serves as it is, its version is not newer than what the request reads after it. The
	// version goes back only with a restore, which runs while the panel is stopped.
	if c.ok && g == c.g && (c.version == nil || version <= c.cfg.ConnVersion) && now.Sub(c.at) < configCacheTTL && !now.Before(c.at) {
		return c.cfg, nil
	}
	cfg, err := build(ctx)
	if err != nil {
		return subsrc.Config{}, err
	}
	c.cfg, c.g, c.at, c.ok = cfg, g, now, true
	return cfg, nil
}

// subNodes is the node syncers' word on the nodes as the subscriptions read it.
type subNodes struct{ m *nodesync.Manager }

func (s subNodes) Health(id int64) (subsrc.NodeHealth, bool) {
	hv, ok := s.m.Health(id)
	return subsrc.NodeHealth{OK: hv.OK, Since: hv.Since, Version: hv.Health.Version, PaymentAccess: hv.Health.PaymentAccess}, ok
}

func (s subNodes) ServedPin(id int64) (string, bool) { return s.m.ServedPin(id) }

// tlsPins is the pin of the certificate NodeTLS picks for a node.
type tlsPins struct{ x *NodeTLS }

func (t tlsPins) Pick(n db.Node) (string, error) {
	c, err := t.x.Pick(n)
	return c.Pin, err
}

// forgetNodeFiles removes what the panel keeps on disk for a node id: its own certificate
// (Options.NodeCerts), the public one ordered for it (<data>/tls/acme-nodes/<id>) and the
// self-signed pair, <data>/tls/nodes/<id>.
func forgetNodeFiles(o Options) func(id int64) error {
	return func(id int64) error {
		var errs []error
		if o.NodeCerts != nil {
			errs = append(errs, o.NodeCerts.Clear(id))
		}
		if o.NodesACME != nil {
			errs = append(errs, o.NodesACME.Forget(id))
		}
		if o.DataDir != "" {
			errs = append(errs, os.RemoveAll(filepath.Join(o.DataDir, "tls", "nodes", strconv.FormatInt(id, 10))))
			errs = append(errs, os.RemoveAll(filepath.Join(o.DataDir, "tls", "acme-nodes", strconv.FormatInt(id, 10))))
		}
		return errors.Join(errs...)
	}
}

// newRouting is the server's routing. Its relays keep off what listens on the exit's server,
// as the cascade's do. Its geo bases live under the data directory, none without one (then a
// rule naming GEOSITE or GEOIP is refused); the nodes get them from the panel alone, so the
// nodes' sync has them before it starts, and a base downloaded anew (by the admin's button or
// the daily run) wakes it: the nodes whose rules name the base take it with their state.
func (p *Panel) newRouting(st *store.Store, set *settings.Settings, o Options, resolve func(context.Context, string) ([]netip.Addr, error), changed func()) *domain.Routing {
	r := &domain.Routing{Store: st, Resolve: resolve, Now: o.Now}
	if p.Nodes != nil {
		r.Host = p.Nodes.HostPorts
	}
	if o.DataDir == "" {
		return r
	}
	p.geoBases = geo.New(geo.Options{Dir: filepath.Join(o.DataDir, "geo"), Settings: set, Log: o.Log, Now: o.Now, Changed: changed})
	r.Geo = p.geoBases
	if p.Nodes != nil {
		p.Nodes.SetGeo(p.geoBases)
	}
	return r
}

// settingsCached is a setting read again only once this process changed a setting
// (settings.Generation) or a minute went by (another process, the CLI): it is asked on
// every request a stranger makes.
func settingsCached(read func(context.Context) (string, error)) func() string {
	var (
		mu   sync.Mutex
		gen  uint64
		at   time.Time
		have bool
		v    string
	)
	return func() string {
		g := settings.Generation()
		mu.Lock()
		defer mu.Unlock()
		if !have || g != gen || time.Since(at) > time.Minute {
			if s, err := read(context.Background()); err == nil {
				v, gen, at, have = s, g, time.Now(), true
			}
		}
		return v
	}
}

// nodeState is what addons with nodes:read and inbounds:read learn of a node: whether the
// panel reached it, its version and connections, which listeners run.
func nodeState(m *nodesync.Manager) func(int64) panelapi.NodeState {
	return func(id int64) panelapi.NodeState {
		if m == nil {
			return panelapi.NodeState{}
		}
		hv, ok := m.Health(id)
		if !ok || hv.CheckedAt.IsZero() {
			return panelapi.NodeState{}
		}
		st := panelapi.NodeState{Known: true, OK: hv.OK, Version: hv.Health.Version, Conns: hv.Health.Conns, Statuses: map[string]bool{}}
		for _, l := range hv.Listeners {
			st.Statuses[l.Name] = l.OK
		}
		return st
	}
}
