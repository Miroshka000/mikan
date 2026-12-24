package app

import (
	"context"
	"crypto/x509"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"mikan/internal/logbuf"
	"mikan/internal/nodetls"
	"mikan/internal/pace"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/bot/chats"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/proxy"
	"mikan/internal/panel/addons/egresspolicy"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/panelapi"
	"mikan/internal/panel/addons/uiserve"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/api"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/autotune"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/geo"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/panel/ipgeo"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/nodeupdate"
	"mikan/internal/panel/notices"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/reach"
	"mikan/internal/panel/selfaddr"
	"mikan/internal/panel/server"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
	"mikan/internal/panel/support"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbackup"
	"mikan/internal/panel/tlscert"
	"mikan/internal/panel/updates"
	"mikan/internal/panel/webhooks"
	"mikan/internal/tgapi"
)

// Panel is the fully wired HTTP side of the panel, without the listener.
type Panel struct {
	// Handler is what the panel's own port serves and SubHandler what the subscriptions' port does, by
	// the name a request comes to (byDomain).
	Handler, SubHandler http.Handler

	Settings *settings.Settings
	// reload is what Run reads the paths and the language with every five seconds.
	reload *settings.Settings
	Nodes  *nodesync.Manager
	Tuner  *autotune.Tuner // nil without nodes
	// NodeUpdates updates the remote nodes to the panel's version; nil without nodes.
	NodeUpdates *nodeupdate.Service
	// Gateway is the panel's side of Telegram: the token, polling, Stars, the alerts' way
	// out; Telegram is the admin's setup of the bot and its broadcasts on top of it.
	Gateway  *tgate.Gateway
	Telegram *botpanel.Panel
	// notices tells the feed of events of the terms and the traffic that run out: the
	// housekeeping runs its rounds.
	notices  *notices.Service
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
	// AddonHost is what the host of addons v3 runs, as it tells the panel; AddonTokens checks
	// the addons' tokens against it (spec §5). AddonGrants changes the grants and the states of
	// the installations, their tokens dropped in the same transaction (§4.9, §11.4).
	AddonHost   *v3store.HostTable
	AddonTokens *v3auth.Tokens
	AddonGrants *v3store.Grants
	// BotHolder keeps the bot's updates for the installation that holds the bot (§8.2); nil when
	// addons v3 are off.
	BotHolder *holder.Holder
	// AddonChats are the chats the admin granted the bot's holder to post to (§8.9).
	AddonChats *chats.Service
	// AddonInbox is where the addons take their work and where what asks one of them waits for it
	// (spec §12.3), AddonControl its control lane: the settings offered, a stop asked for, and what
	// the panel tells an addon by itself. AddonHealths tells how the installations do (§12.4).
	AddonInbox   *inbox.Dispatcher
	AddonControl *inbox.Control
	AddonHealths *inbox.Healths
	// addonReader reads what the host of addons v3 says through its files and fills AddonHost; it has
	// read nothing where addons v3 are off, so it tells of no feature of the host.
	addonReader *v3host.Reader
	// addonV3Host asks that host to act: to run what the grants approve and to stop an installation at
	// once; nil where addons v3 are off, or without a data directory.
	addonV3Host *v3host.Host
	// AddonMove carries the addons of v1 and v2 over to v3; nil where addonV3Host is.
	AddonMove *v3migrate.Runner
	// botKeeper has the official bot answer where no addon does; nil where addonV3Host is.
	botKeeper *botKeeper
	// addonEgress keeps what the addons may reach outside; nil where addons v3 are off.
	addonEgress *egresspolicy.Keeper
	// addonFetches makes the requests the addons ask the panel for (spec §9.3); a change of a grant
	// ends those of its installation.
	addonFetches *netfetch.Runner
	// AddonSecrets keeps what the admin enters as a secret of an addon, encrypted (spec §9.3).
	AddonSecrets *v3secrets.Service
	// AddonPayments are the payment adapters of protocol v3 as payment methods (spec §8.14).
	AddonPayments *v3pay.Service
	// addonActivity counts what the addons read of personal data and are refused (§6.9).
	addonActivity *activity.Recorder
	// addonV3Workers are what addons v3 do in the background: Run runs them, none where they are off.
	addonV3Workers []func(context.Context)
	// addonUI keeps the bundles of the addons' pages: the housekeeping sweeps their files; nil
	// without a data directory.
	addonUI *v3store.UIBundles
	// addonsAPI is the API's handler the addon listener of protocol v3 serves, addonBot the Bot API of the
	// installation that holds the bot; nil where addons v3 are off, or without a data directory.
	addonsAPI http.Handler
	addonBot  *proxy.Handler
	// addonIndex reads the catalog, the registry and the sources of addons v3, and one of
	// addonV3Workers keeps them fresh; nil where addons v3 are off.
	addonIndex *v3index.Index

	lists     *filters.Lists // the ingress filter's lists of scanners: Run downloads them
	geoBases  *geo.Manager   // the routing's geo bases: Run downloads them; nil without DataDir
	server    *server.Server
	frames    *uiserve.Pages  // the addons' pages in the admin panel; nil without addons v3 or DataDir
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
	// lockouts holds back the notices of locked sign-ins that come close together.
	lockouts lockouts
	now      func() time.Time
	log      *slog.Logger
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
	// LocalNodeOff is a panel installed without a node of its own (MIKAN_LOCAL_NODE=off): no
	// syncer runs node 1, its servers are in no subscription and nothing new goes to it.
	LocalNodeOff bool
	// AddonsV3: the addons of protocol v3 are on, their listener runs (MIKAN_ADDONS_LISTEN).
	// Without it nothing of theirs is set up (api.Deps.AddonsV3).
	AddonsV3 bool
	// AddonKeys encrypts the secrets of the addons of protocol v3 under the panel's master key; nil:
	// the panel has none, and keeps and reads no secret.
	AddonKeys *v3secrets.Keyring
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
	// TelegramLimits pace what goes to it; zero means tgapi.DefaultLimits.
	TelegramLimits tgapi.Limits
	// SubPort moves the subscription port (0: none) and SubPortError says why the saved
	// one is not served; nil where the panel runs no server (tests, the CLI).
	SubPort      func(port int) error
	SubPortError func() string
	// SubDomain serves a new subscription domain; SubCerts is its certificate. nil where
	// the panel runs no server, and in development.
	SubDomain func(name string)
	SubCerts  *acme.Manager
	// AddonsCerts is the addons' domain's certificate (acme.AddonsDomain); nil where the panel
	// runs no server, and in development.
	AddonsCerts *acme.Manager
	// AddonsOrigins are the domains the addons' pages go by; nil is what the panel's TLS answers at
	// (Options.addonsOrigins), tests set their own.
	AddonsOrigins uiserve.Origins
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
	// EgressSpool is where the egress proxy of addons v3 writes down what they send out
	// (config.EgressDirs), for the panel to take in; "": the panel takes nothing (tests).
	EgressSpool string
	// EgressPolicy is where the panel puts the policy that proxy goes by (config.EgressDirs), and
	// AddonsSubnet the subnet of the addons' bridge; "": the panel makes none (tests).
	EgressPolicy string
	AddonsSubnet netip.Prefix
	// fetchAllowed and fetchRoots let net/fetch reach the servers of a test on 127.0.0.1
	// (egress.Options.Allowed, netfetch.Client.Roots): only a test of this package can set them.
	fetchAllowed func(netip.Addr) bool
	fetchRoots   *x509.CertPool
	// Releases finds the release to update to; nil never checks.
	Releases updates.Source
	// WarpAPI is Cloudflare's WARP client API; "" is the real one.
	WarpAPI string
	// AddonsCatalog is the marketplace's signed catalog; "" is the real one.
	AddonsCatalog string
	// AddonsCommunity is the registry of community addons; "" is the real one.
	AddonsCommunity string
	// AddonsV3Catalog and AddonsV3Registry are those of protocol v3, with the keys they hang on; the
	// zero Site is the real one with the keys of the build.
	AddonsV3Catalog, AddonsV3Registry v3index.Site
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
	w.addonIndex()
	w.addonsV3()
	w.addonInstaller()
	w.addonMigration()
	w.addonStartRetry()
	w.botKeeper()
	w.addonTrust()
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
	w.p.addonsAPI = apiHandler
	w.botProxy()
	w.server(apiHandler)
	return w.p, nil
}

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
	workers = append(workers, p.addonV3Workers...)
	workers = append(workers, p.address.Run, p.Gateway.Run, p.Billing.Run, p.AddonsAPI.Run, p.AddonsAPI.RunPush, p.Webhooks.Run, (&botAddon{p: p}).Run, p.Updates.Run, p.Alerts.Run, p.Backups.Run, p.Importer.Run,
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

// configBuildTime bounds the building of a config, which every other request for a subscription waits for.
const configBuildTime = 30 * time.Second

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
	// The config is everybody's: whoever asks first, an addon too, it is built by the panel's connections
	// and to the end.
	building, cancel := context.WithTimeout(store.ForPanel(context.WithoutCancel(ctx)), configBuildTime)
	defer cancel()
	cfg, err := build(building)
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
