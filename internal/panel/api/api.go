package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"mikan/internal/hostchan"
	"mikan/internal/logbuf"
	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/action"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/bot/ask"
	"mikan/internal/panel/addons/bot/chats"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/once"
	"mikan/internal/panel/addons/pages"
	"mikan/internal/panel/addons/v3alerts"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/autotune"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/certcheck"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/geo"
	"mikan/internal/panel/ipgeo"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/nodeupdate"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/reach"
	"mikan/internal/panel/secure"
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
	"mikan/internal/panel/warp"
	"mikan/internal/panel/webhooks"
	submodel "mikan/internal/sub/model"
)

type Deps struct {
	Version    string
	Store      *store.Store
	Settings   *settings.Settings
	Sessions   *auth.Sessions
	IPLimit    *auth.Limiter
	UserLimit  *auth.Limiter
	TOTP       *auth.TOTPGuard
	TrustProxy bool
	Log        *slog.Logger
	// AddonGate serves the addon listener (spec §5, §6); nil: no addon gets in.
	AddonGate *AddonGate
	// AddonGrants changes the grants of addons v3 and keeps the admin's developer mode (spec §2.8,
	// §4.8, §4.9); nil in tests that do not need it.
	AddonGrants *v3store.Grants
	// AddonSettings reads and saves the settings of addons v3 (spec §12.5); nil in tests that do not
	// need them.
	AddonSettings *v3settings.Service
	// AddonPayments are the payment adapters of addons v3 as payment methods (spec §8.14); nil: there
	// are none.
	AddonPayments *v3pay.Service
	// AddonInstalls runs the installations of addons v3 and tells how they do (spec §11.4, §12.4).
	AddonInstalls AddonInstalls
	// AddonMove is what came of the addons of v1 and v2 (spec §16.8); nil where addons v3 are off.
	AddonMove *v3migrate.Desk
	// AddonAlerts keeps what addons v3 tell the admin and sends it to his alert channels (spec §8.8).
	AddonAlerts *v3alerts.Service
	// AddonQuestions asks the owner of a subscription what an addon v3 wants done with it (spec §8.5).
	AddonQuestions *ask.Questions
	// AddonChats grants addons v3 the chats they post to as the bot's holder (spec §8.9).
	AddonChats *chats.Service
	// BotHolder turns the bot from one addon of v3 to another (spec §8.2); nil where they are off (AddonsV3).
	BotHolder *holder.Holder
	Now       func() time.Time
	// LocalNodeOff is a panel installed without a node of its own (MIKAN_LOCAL_NODE=off): the
	// UI is told so (local_node), and what would go to node 1 is refused (no_local_node).
	LocalNodeOff bool
	// AddonsV3: the panel runs the addons of protocol v3, their listener is on
	// (MIKAN_ADDONS_LISTEN). Until they are released nothing of theirs is set up on a panel
	// without it: the UI is told so (addons_v3), and the addons' domain is refused
	// (addons_v3_off).
	AddonsV3 bool
	// AddonsV3Off tells what the server lacks for them where they are off, "" when the host names
	// nothing; nil without a host.
	AddonsV3Off func() string

	Users     *domain.Users
	Inbounds  *domain.Inbounds
	Devices   *domain.Devices
	Packages  *domain.Packages
	Campaigns *domain.Campaigns
	Balancer  *domain.Balancer
	Pool      *domain.Pool
	Changes   domain.Changes
	Online    func() map[string]nodeapi.Online
	// NodeOnline is the live view of each node apart, by node id (nodesync.Manager.OnlineByNode);
	// nil when the panel runs without nodes.
	NodeOnline func() map[int64]map[string]nodeapi.Online
	// ResetSlots has a node (0: every node) close the slots' connections and keep their
	// access (nodesync.Manager.ResetSlots); nil when the panel runs without nodes.
	ResetSlots func(ctx context.Context, node int64, slots []string) []nodesync.ConnReset
	// Speed reads a user's live effective speed, FUP window usage and active boost
	// (nodesync.Manager.SpeedTracker); nil when the panel runs without nodes.
	Speed     *domain.SpeedTracker
	Cert      func() acme.Status
	RenewCert func()
	// RenewCertNow tries the panel's certificate now and waits up to wait for the outcome;
	// done is false when the order still runs then. nil in development.
	RenewCertNow func(ctx context.Context, wait time.Duration) (st acme.Status, done bool)
	// NodeTLS is the certificate a node's protocols on TLS use now; nil: not known.
	NodeTLS func(ctx context.Context, n db.Node) *NodeTLSView
	// RenewNodeCert orders a remote node's public certificate now (acme.Nodes.Renew).
	RenewNodeCert func(ctx context.Context, id int64, wait time.Duration) (acme.NodeStatus, bool, error)
	// WakeNodeCerts has every remote node's certificate looked at now: another CA.
	WakeNodeCerts func()
	// CheckCerts is «Проверить сертификат»; nil in development.
	CheckCerts func(ctx context.Context) (certcheck.CertReport, error)
	// RoutesPreview renders the built-in Clash profile with routing in place of the saved
	// one, and what the other cores make of its groups (subsrc.Handler.Preview); nil: no
	// preview.
	RoutesPreview func(ctx context.Context, req subsrc.PreviewRequest) (subsrc.Preview, error)
	// CheckTemplate checks a subscription template of a core (subsrc.Handler.CheckTemplate);
	// nil: unchecked. TemplatePreview renders one (subsrc.Handler.PreviewTemplate); nil: no
	// preview.
	CheckTemplate   func(ctx context.Context, core submodel.Core, src string) error
	TemplatePreview func(ctx context.Context, req subsrc.TemplatePreview) (subsrc.Preview, error)
	// HappLink is the Happ crypt link of a user's subscription (subsrc.Handler.HappLink); nil: none.
	HappLink func(ctx context.Context, u db.User) (string, error)
	// HappGeoCheck reports the combined geoip/geosite size of a Happ routing setting.
	HappGeoCheck func(ctx context.Context, routing string) *subsrc.GeoWeight
	// ServerNames are the names a client given every server sees, by host id
	// (subsrc.Handler.ServerNames); nil: the order of the subscription shows none.
	ServerNames func(ctx context.Context) (map[int64]string, error)
	// SubPreview is what an app would get of a user's subscription, nothing changed
	// (subsrc.Handler.PreviewUser); nil: the panel serves no subscriptions.
	SubPreview func(ctx context.Context, u db.User, in subsrc.PreviewInput) (subsrc.UserPreview, error)
	// Nodes is the live side of the nodes; nil when the panel runs without them.
	Nodes NodeRuntime
	// PanelCert is the client certificate remote nodes pin; their join keys carry its hash.
	PanelCert func() (nodetls.Pair, error)
	// Tuner reports what the automatic moves see; nil when the panel runs without nodes.
	Tuner interface {
		Status(inboundID int64) (autotune.Status, bool)
	}
	// Telegram is the admin's setup of the subscription owners' bot: its menu, texts and
	// broadcasts.
	Telegram *botpanel.Panel
	// Gateway is the panel's side of Telegram: the token, the route, the bot's status, the
	// admin's chat and the channel.
	Gateway *tgate.Gateway
	// Discord checks the Discord webhook of the admin's alerts before it is saved; nil: the
	// real Discord.
	Discord DiscordChecker
	// Backups send the database to the admin's Telegram chat; nil in tests.
	Backups *tgbackup.Service
	// Importer brings users over from another panel; nil in tests that do not need it.
	Importer *panelimport.Importer
	// Billing sells tariffs; SubBase is https://host:port/<sub path> ("" without an address).
	Billing *billing.Service
	// Warp registers WARP accounts with Cloudflare.
	Warp    warp.Client
	SubBase func(ctx context.Context) string
	// SubPort opens subscriptions on a port of their own (0: closes it); SubPortError says
	// why the saved one is not served. nil: the panel runs no server (tests).
	SubPort      func(port int) error
	SubPortError func() string
	// SubDomain serves a new subscription domain ("" none): its requests, its certificate.
	// SubCerts is that certificate. nil in development and tests.
	SubDomain func(name string)
	SubCerts  SubCerts
	// AddonsCert is the addons' domain's certificate (acme.Manager.Status); nil in development
	// and tests.
	AddonsCert func() acme.Status
	// AddonsDomainReady says whether the addons' pages open on the addons' domain now
	// (uiserve.Pages.OnDomain); nil in tests.
	AddonsDomainReady func() bool
	// StageCert gets the certificate for a new name of the panel ready before the name is
	// saved (acme.Manager.Stage), StageSubCert the subscription domain's, StageAddonsCert the
	// addons' domain's; nil in development.
	StageCert, StageSubCert, StageAddonsCert func(ctx context.Context, id string, wait time.Duration) acme.Staged
	// AddressChanged follows a change of the panel's address saved just now: the former
	// names keep their certificates, the panel's node its self-steal site, the bot's button
	// and the nodes follow; nil in tests.
	AddressChanged func(ctx context.Context)
	// Formers are the former names and their certificates (acme.Formers.Status); nil in
	// development, where the saved list is shown as it is.
	Formers func() []acme.FormerStatus
	// FormerRemoved follows a former name the admin let go; nil in tests.
	FormerRemoved func(ctx context.Context, name string)
	// AddressCheck is the panel's last look at its server's address (selfaddr.Watcher);
	// nil where the panel does not look (development, tests).
	AddressCheck func() selfaddr.AddressStatus
	// LoginLocked tells the admin that the sign-in was just locked after failed attempts
	// (lockedOut); nil: nobody is told, the journal has it.
	LoginLocked func(ctx context.Context, l LoginLock)
	// SetCert installs the admin's own certificate for the panel, ClearCert goes back to
	// Let's Encrypt; nil in development.
	SetCert   func(ctx context.Context, certPEM, keyPEM []byte) error
	ClearCert func() error
	// NodeCerts keeps the nodes' own certificates; nil: nodes cannot have one.
	NodeCerts *tlscert.NodeStore
	// ForgetNode removes the certificates and keys kept on disk for a node id; nil: none.
	ForgetNode func(id int64) error
	// Updates knows the newest release and talks to the host updater; nil in tests.
	Updates *updates.Checker
	// NodeUpdates updates the remote nodes to the panel's version; nil without nodes.
	NodeUpdates *nodeupdate.Service
	// Addons are the marketplace's payment adapters; nil in tests.
	Addons *addons.Manager
	// AddonIndex is what the catalog, the registry and the sources publish for addons v3; nil where
	// they are off (AddonsV3).
	AddonIndex *v3index.Index
	// AddonInstaller installs, updates and rolls back the addons of v3 (spec §4.8, §11.5); nil where
	// they are off (AddonsV3).
	AddonInstaller *v3install.Service
	// AddonSuccessors finds the versions of v3 of the addons of v1 and v2 that stopped (spec §16.8); nil
	// where AddonInstaller is.
	AddonSuccessors *v3migrate.Successors
	// Pages are the addons' own pages in the admin panel; nil: none.
	Pages *pages.Pages
	// AddonPages are the pages of the addons of protocol v3 (spec §8.6); nil: none.
	AddonPages *AddonPages
	// Webhooks sends the events to the addresses the admin names; nil in tests that do not
	// need it.
	Webhooks *webhooks.Service
	// IngressLists keeps the ingress filter's lists of scanners and downloads them; nil in
	// tests that do not need it.
	IngressLists *filters.Lists
	// Routing is the server's routing (external proxies, groups, profiles of rules); nil in
	// tests that do not need it.
	Routing *domain.Routing
	// RoutingGeo keeps the routing's geo bases; nil: none, and rules naming GEOSITE or GEOIP
	// are refused.
	RoutingGeo *geo.Manager
	// Resolve looks a name up for what the panel dials on the admin's word (a REALITY
	// target); nil asks the system's resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// DNS checks that a domain leads to the panel's or the node's server; nil: unchecked
	// (tests, development).
	DNS *dnscheck.Checker
	// Reach checks ports of a node or any server from Russia (Globalping); nil: not offered.
	Reach *reach.Client
	// Geo asks public geo bases which country an address is in; nil: not offered.
	Geo *ipgeo.Client
	// DataDir is the panel's data directory, whose disk "Check server" looks at; "": none.
	DataDir string
	// Support keeps the support grants (internal/panel/support); nil in tests that do not
	// need it: no grant then opens anything.
	Support *support.Service
	// Logs holds the last lines of the panel's log for the Diagnostics page; nil: none.
	Logs *logbuf.Buffer
	// Host asks the panel's own server for `mikan doctor` and a restart of the containers
	// (the files its units watch); nil: not offered.
	Host *hostchan.Channel
}

// NodeRuntime is what the API needs from the running nodes.
type NodeRuntime interface {
	Health(id int64) (nodesync.HealthView, bool)
	// Validate runs mihomo's parser on an inbound on the node that will run it.
	Validate(ctx context.Context, id int64, req nodeapi.ValidateRequest) error
	// Retire makes a node drop its listeners and users before it is removed.
	Retire(ctx context.Context, id int64) error
	NodesChanged()
	// ScanTargets looks for REALITY targets from the node itself (its RTTs, its routes).
	ScanTargets(ctx context.Context, id int64, req nodeapi.TargetScanRequest) (nodeapi.TargetScan, error)
	// CheckTarget tests a REALITY target from the node that dials it, its own site on
	// loopback too, which no one else reaches.
	CheckTarget(ctx context.Context, id int64, req nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error)
	// Warp checks the node's way out through WARP; force skips the node's cached answer.
	Warp(ctx context.Context, id int64, force bool) (nodeapi.WarpStatus, error)
	// Probe checks the internet through one outbound of a node (NODE-<id> of a cascade, and
	// the routing's EXT-<id> and GRP-<id> the node runs).
	Probe(ctx context.Context, id int64, proxy string) (nodeapi.ProbeResult, error)
	// ProbeExt checks the internet from a node through an external proxy given whole, which
	// the node builds for the check alone.
	ProbeExt(ctx context.Context, id int64, e nodeapi.ExtOutbound) (nodeapi.ProbeResult, error)
	// SpeedTest measures a node's own way to the internet.
	SpeedTest(ctx context.Context, id int64) (nodeapi.SpeedTest, error)
	// ServiceRegions asks the sites from a node what they make of its address.
	ServiceRegions(ctx context.Context, id int64) (nodeapi.ServiceRegions, error)
	// CheckNow asks a node for its health at once (Check node, a node's hello).
	CheckNow(ctx context.Context, id int64) (nodesync.HealthView, bool)
	// Hello is a node's last hello since the panel started.
	Hello(id int64) (nodesync.HelloView, bool)
	// Diagnose asks a node how its server is: DNS, the internet, GitHub, disk, memory.
	Diagnose(ctx context.Context, id int64) (nodeapi.Diagnosis, error)
	// Logs is a node's own log, the last tail lines, secrets cut out.
	Logs(ctx context.Context, id int64, tail int) (nodeapi.Logs, error)
	// HostDoctor has a node's server run `mikan doctor` and returns its report.
	HostDoctor(ctx context.Context, id int64) (nodeapi.HostReport, error)
	// HostRestart has a node's server restart its containers.
	HostRestart(ctx context.Context, id int64) (nodeapi.RestartAccepted, error)
	// Terminal opens a support terminal session on a node's server: the stream of frames
	// (hostchan.ReadFrame); closing it ends the session.
	Terminal(ctx context.Context, id int64, o nodeapi.TerminalOpen) (net.Conn, error)
	// Recordings lists the terminal recordings on a node's server.
	Recordings(ctx context.Context, id int64) (nodeapi.RecordingList, error)
	// Recording returns one of them.
	Recording(ctx context.Context, id int64, name string) ([]byte, error)
}

type ctxKey int

const (
	keyClient ctxKey = iota
	keySession
	keyOutsideWork // *atomic.Bool of an addon's call: see markOutsideWork
	keyAddonAction // *addonAction of an addon's change: see h.audit
	keyAddonCaller // addonCaller of an addon's call
)

type client struct{ IP, UserAgent string }

type handlers struct {
	d         Deps
	api       huma.API
	dummyHash string
	// hashSem bounds the password hashes that run at once (see verifyPassword).
	hashSem chan struct{}

	pendingMu sync.Mutex
	pending   map[int64]pendingTOTP

	// passkeyMu guards the passkey ceremonies under way (passkeys.go): adding one, by admin,
	// and signing in, by the ceremony's id.
	passkeyMu     sync.Mutex
	passkeyAdd    map[int64]passkeyCeremony
	passkeyLogins map[string]passkeyCeremony

	// identityMu guards the sign-ins through GitHub and Telegram under way (identities.go):
	// the round trips through GitHub by state, the tickets they left, the Telegram links begun
	// by admin, and the Telegram signatures already taken.
	identityMu      sync.Mutex
	githubStates    map[string]githubState
	identityTickets map[string]identityTicket
	telegramLinks   map[int64]time.Time
	telegramUsed    map[string]time.Time

	metricsCache metricsCache

	// pageManifests are the manifests the pages of the addons are opened by, by iid
	// (addonManifest).
	pageManifests once.Latest[readManifest]
	// pageCalls counts the calls of the addons' pages a second, by installation, and pageScans bounds
	// how many of them are looked through at once (callAddonPageRPC).
	pageCalls *v3auth.Limiter
	pageScans chan struct{}

	// speedCooldown spaces the speed tests of a node.
	speedCooldown speedCooldown

	// terms are the open support terminal sessions (terminal.go).
	terms terminalHub
}

var plainArraysOnce sync.Once

// Config builds the huma config shared by the server and the `mikan openapi` command.
func Config(version string) huma.Config {
	// Handlers always return non-nil slices; nullable arrays would force null checks in the UI. Set
	// once: an API being built at the same time reads it for each of its schemas.
	plainArraysOnce.Do(func() { huma.DefaultArrayNullable = false })
	cfg := huma.DefaultConfig("mikan", version)
	// No docs UI, no spec endpoint and no $schema links at runtime: the spec is
	// exported by the CLI at build time for the TypeScript client.
	cfg.DocsPath = ""
	cfg.OpenAPIPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil
	cfg.Info.Description = "REST API панели mikan. Все пути — под секретным адресом админки: https://<панель>/<секретный путь>/api/v1/…\n\n" +
		"Скрипты и интеграции авторизуются ключом API (Настройки → API): заголовок `Authorization: Bearer mk_…`. " +
		"Ключ «чтение» выполняет только GET и не получает ссылок подписок и секретных адресов; «полный» меняет данные, кроме входа, сессий, самих ключей и операций, где уходят деньги, ключи и адреса клиентов (они помечены «только сессия»).\n\n" +
		"Админка в браузере ходит с cookie сессии; изменяющие запросы тогда требуют заголовок `X-CSRF-Token` из `GET /auth/me`.\n\n" +
		"«Доступ для поддержки» (Настройки → Безопасность) даёт оператору временный токен `ms_…`: `Authorization: Bearer ms_…` или вход по ссылке в браузере (`POST /support/enter`). " +
		"Уровень `view` только читает, `change` ещё и меняет; вход, ключи, сессии, журнал, секретные адреса и сам доступ закрыты всегда (403 `support_denied`). Без галочки «показывать подписчиков» имена, Telegram и ссылки скрыты. Кто он и до какого времени: `GET /support/whoami`.\n\n" +
		"Ошибки — RFC 9457 (application/problem+json): `detail` — код ошибки, `errors[].message` — код по полю.\n\n" +
		"## Подписка в приложениях\n\n" +
		"Ссылка подписки (`sub_url` пользователя) отдаёт конфиг и заголовки, которые читают приложения: " +
		"`profile-title` — название профиля (настройка `sub_title`, пусто — бренд), `announce` — строка над профилем или под его названием (`sub_announce`), " +
		"`subscription-userinfo` — трафик и срок, `support-url`, `profile-web-page-url`. Настраиваются в `PATCH /api/v1/settings`.\n\n" +
		"Приложение Mikan, приславшее `X-Mikan-Features: groups`, получает ещё `X-Mikan-Groups`: `base64:` и JSON групп серверов подписки — " +
		"`v` (1), `resets_at` (когда трафик периода начнётся заново, unix), `groups[]`: `id`, `name`, `mode` (`own` — свой лимит, `unlimited` — отдельно без лимита, `main` — общий трафик), " +
		"`used`, `limit`, `extra` (осталось в пакетах группы), `left`, `state` (`active` или `exhausted` — лимит кончился, серверов группы нет в профиле) и `proxies` — имена серверов группы в этом же профиле " +
		"(`null`, если имена не уместились: заголовок держится в 1,5 КБ). Закрытые для клиента группы не передаются. Другим приложениям ответ не меняется.\n\n" +
		"В `sub_title` и `sub_announce` подставляются переменные каждого пользователя: `{brand}` — бренд, `{name}` — имя, " +
		"`{date}` — дата окончания (ДД.ММ.ГГГГ, МСК), `{days}` — дней осталось, `{used}` — израсходовано, `{left}` — осталось трафика, " +
		"`{total}` — лимит с пакетами, `{devices}` — привязанные устройства (`2/3`; без лимита `2`; `∞`, когда привязки нет и лимита тоже). Без срока или лимита — `∞`. Неизвестное слово в фигурных скобках остаётся текстом. Если название после подстановки пустое, берётся бренд. Пример: `{brand} · до {date}`."
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"apiKey":     {Type: "http", Scheme: "bearer", Description: "Ключ API: Authorization: Bearer mk_…"},
		"session":    {Type: "apiKey", In: "cookie", Name: auth.CookieName, Description: "Сессия админки + заголовок X-CSRF-Token на изменяющих запросах"},
		"supportKey": {Type: "http", Scheme: "bearer", Description: "Токен доступа для поддержки: Authorization: Bearer ms_…"},
	}
	cfg.Security = []map[string][]string{{"apiKey": {}}, {"session": {}}, {"supportKey": {}}}
	return cfg
}

// secretBody is of an operation whose body has values that never come back: huma quotes a body it
// refuses, or the part of it, in the details of the refusal.
var secretBody = map[string]any{"secretBody": true}

func hasSecretBody(ctx huma.Context) bool {
	if ctx == nil || ctx.Operation() == nil {
		return false
	}
	secret, _ := ctx.Operation().Metadata["secretBody"].(bool)
	return secret
}

// withoutValues are errs of a refusal of huma's without what they quote of the request.
func withoutValues(errs []error) []error {
	out := make([]error, len(errs))
	for i, err := range errs {
		out[i] = err
		var d *huma.ErrorDetail
		if errors.As(err, &d) {
			out[i] = &huma.ErrorDetail{Location: d.Location, Message: d.Message}
		}
	}
	return out
}

var hideInternalOnce sync.Once

// hideInternal keeps the text of unexpected errors (SQL constraints, file paths) out of
// responses: huma would put it into the 500 body. It is logged instead. What a refusal says of the
// request is bounded (boundedDetails).
func hideInternal(log *slog.Logger) {
	hideInternalOnce.Do(func() {
		base := huma.NewError
		huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
			if status >= 500 && len(errs) > 0 {
				logInternal(log, status, errors.Join(errs...))
				return base(status, msg)
			}
			return base(status, msg, boundedDetails(errs)...)
		}
		huma.NewErrorWithContext = func(ctx huma.Context, status int, msg string, errs ...error) huma.StatusError {
			if hasSecretBody(ctx) {
				errs = withoutValues(errs)
			}
			return huma.NewError(status, msg, errs...)
		}
	})
}

// logInternal logs what an answer of status 5xx carried.
func logInternal(log *slog.Logger, status int, err error) {
	if log != nil {
		logFailure(context.Background(), log, "api internal error", err, "status", status)
	}
}

// logFailure logs the err a request came to, with what of it as the message. A request its client
// gave up on (the page closed or went on, an addon hung up, its context canceled) is no fault of the
// panel's: it is a debug line, not an error an admin goes looking into.
func logFailure(ctx context.Context, log *slog.Logger, what string, err error, args ...any) {
	level := slog.LevelError
	if errors.Is(err, context.Canceled) {
		level, args = slog.LevelDebug, append(args, "canceled_by_client", true)
	}
	log.Log(ctx, level, what, append(args, "err", err)...)
}

func New(d Deps) (http.Handler, huma.API, error) { return newAPI(d, (*handlers).middleware) }

// newAPI is New with the gate every request passes before its handler; a test lets one in past
// the credentials.
//
//nolint:funlen // a call for each part of the API, one after another
func newAPI(d Deps, gate func(h *handlers, ctx huma.Context, next func(huma.Context))) (http.Handler, huma.API, error) {
	hideInternal(d.Log)
	mux := http.NewServeMux()
	api := newMarkedAPI(mux, Config(d.Version))
	dummy, err := auth.HashPassword(secure.Token(32))
	if err != nil {
		return nil, nil, err
	}
	h := &handlers{d: d, api: api, dummyHash: dummy, hashSem: make(chan struct{}, 4), pending: map[int64]pendingTOTP{},
		pageCalls: v3auth.NewLimiter(), pageScans: make(chan struct{}, pageCallScans),
		passkeyAdd: map[int64]passkeyCeremony{}, passkeyLogins: map[string]passkeyCeremony{},
		githubStates: map[string]githubState{}, identityTickets: map[string]identityTicket{}, telegramLinks: map[int64]time.Time{}, telegramUsed: map[string]time.Time{}}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { gate(h, ctx, next) })
	h.registerAuth()
	h.registerPasskeys()
	h.registerIdentities()
	h.registerUsers()
	h.registerUsersBatch()
	h.registerUsersBatchGet()
	h.registerUserTemplates()
	h.registerFolders()
	h.registerCustomFields()
	h.registerGroups()
	h.registerGroupPage()
	h.registerSubPreview()
	h.registerHapp()
	h.registerCatalog()
	h.registerInbounds()
	h.registerSubOrder()
	h.registerSections()
	h.registerTargets()
	h.registerPosture()
	h.registerSitePage()
	h.registerStats()
	h.registerNodeTraffic()
	h.registerNodeClients()
	h.registerDeviceReports()
	h.registerMetrics()
	h.registerBackups()
	h.registerImport()
	h.registerSettings()
	h.registerFingerprints()
	h.registerSubPage()
	h.registerSubPageApps()
	h.registerSubRules()
	h.registerAppReports()
	h.registerSubTemplates()
	h.registerSubSnippets()
	h.registerRoutes()
	h.registerCerts()
	h.registerSubDomain()
	h.registerCampaigns()
	h.registerBalance()
	h.registerWallet()
	h.registerSites()
	h.registerTelegram()
	h.registerUpdates()
	h.registerNodes()
	h.registerNodeProfiles()
	h.registerNodeChecks()
	h.registerGeo()
	h.registerTorrent()
	h.registerFilters()
	h.registerIngressLists()
	h.registerExitDNS()
	h.registerSpeedTests()
	h.registerNodeUpdates()
	h.registerAPIKeys()
	h.registerWebhooks()
	h.registerPayments()
	h.registerPromocodes()
	h.registerAddons()
	h.registerPaymentMethods()
	h.registerAddonSources()
	h.registerMarketplace()
	h.registerBotSlot()
	h.registerAddonStorage()
	h.registerAddonPages()
	h.registerAddonPagesV3()
	h.registerAddonSession()
	h.registerAddonInbox()
	h.registerAddonStatus()
	h.registerAddonBot()
	h.registerAddonLinks()
	h.registerAddonService()
	h.registerAddonNetFetch()
	h.registerAddonOpenAPI()
	h.registerAddonKV()
	h.registerAddonShop()
	h.registerAddonAccount()
	h.registerAddonBalance()
	h.registerAddonAnnotations()
	h.registerAddonAccountActs()
	h.registerAddonInvoices()
	h.registerAddonTopups()
	h.registerAddonUIBundle()
	h.registerAddonDevMode()
	h.registerAddonGrantRequests()
	h.registerAddonSettings()
	h.registerAddonInstalls()
	h.registerAddonMarketV3()
	h.registerAddonLocal()
	h.registerAddonAlerts()
	h.registerAddonActivity()
	h.registerAddonChats()
	h.registerAddonHolder()
	h.registerWarp()
	h.registerCascade()
	h.registerServerRouting()
	h.registerPools()
	h.registerPackages()
	h.registerAudit()
	h.registerSupport()
	h.registerHostOps()
	h.registerTerminal(mux)
	if d.Support != nil {
		d.Support.SetEndedHook(h.grantEnded)
	}
	return noStore(maskResponses(mux)), api, nil
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *handlers) middleware(ctx huma.Context, next func(huma.Context)) {
	// The listener is chosen first: on the addon listener neither public operations nor the
	// cookie nor X-Forwarded-For count (spec §5.3).
	if v3auth.OnAddonListener(ctx.Context()) {
		h.addonRequest(ctx, next)
		return
	}
	if h.addonOnMainListener(ctx) {
		return
	}
	r, _ := humago.Unwrap(ctx) // ctx.Header gives the first line of a header alone
	ctx = huma.WithValue(ctx, keyClient, client{IP: server.ClientIP(r.Header, r.RemoteAddr, h.d.TrustProxy), UserAgent: r.UserAgent()})
	op := ctx.Operation()
	mutating := mutates(op.Method)
	if mutating && !sameOrigin(ctx) {
		_ = huma.WriteErr(h.api, ctx, http.StatusForbidden, "csrf")
		return
	}
	if public, _ := op.Metadata["public"].(bool); public {
		next(ctx)
		return
	}
	// Whoever gets in below, with a session, an API key or a support grant, acts for the admin.
	ctx = huma.WithContext(ctx, action.With(ctx.Context(), action.Call{Actor: action.Admin}))
	if ctx.Header("Authorization") != "" {
		h.bearer(ctx, next, mutating)
		return
	}
	ck, err := huma.ReadCookie(ctx, auth.CookieName)
	if err != nil {
		_ = huma.WriteErr(h.api, ctx, http.StatusUnauthorized, "unauthorized")
		return
	}
	sess, err := h.d.Sessions.Lookup(ctx.Context(), ck.Value)
	if err != nil {
		if err != auth.ErrNoSession {
			h.d.Log.Error("session lookup", "err", err)
			_ = huma.WriteErr(h.api, ctx, http.StatusInternalServerError, "internal error")
			return
		}
		_ = huma.WriteErr(h.api, ctx, http.StatusUnauthorized, "unauthorized")
		return
	}
	if mutating && !secure.Equal(ctx.Header("X-CSRF-Token"), sess.CsrfToken) {
		_ = huma.WriteErr(h.api, ctx, http.StatusForbidden, "csrf")
		return
	}
	// A support operator's session is the grant's: it lives as long as the grant and goes
	// only where support access lets it (support.go).
	if sess.SupportGrantID.Valid {
		h.supportSession(ctx, next, mutating, sess)
		return
	}
	next(huma.WithValue(ctx, keySession, sess))
}

// mutates: a request of any method but GET and HEAD may change something.
func mutates(method string) bool {
	return method != http.MethodGet && method != http.MethodHead
}

// sameOrigin rejects cross-site browser requests. Non-browser clients send neither
// Sec-Fetch-Site nor Origin; they still need the CSRF header for authenticated calls.
func sameOrigin(ctx huma.Context) bool {
	h := http.Header{"Sec-Fetch-Site": {ctx.Header("Sec-Fetch-Site")}, "Origin": {ctx.Header("Origin")}}
	return server.FetchSite(h, ctx.Host()) != server.SiteCross
}

func clientOf(ctx context.Context) client {
	c, _ := ctx.Value(keyClient).(client)
	return c
}

func sessionOf(ctx context.Context) db.Session {
	s, _ := ctx.Value(keySession).(db.Session)
	return s
}

// audit writes a line of the journal of what a handler did. The first line of an addon's change
// goes to the one written in the change's own transaction (addonAction).
func (h *handlers) audit(ctx context.Context, adminID int64, action, targetType, targetID string, details any) {
	if who, admins := auditActorOf(ctx); who != nil {
		if !admins {
			adminID = 0
		}
		details = withAuditActor(details, who)
	}
	e := audit.Entry{AdminID: adminID, Action: action, TargetType: targetType, TargetID: targetID, IP: clientOf(ctx).IP, Details: details}
	if !h.auditAction(ctx, e) {
		h.auditLine(ctx, e)
	}
	// A failed sign-in that used up an allowance locked the sign-in, whichever way it came
	// (a password, a code, a passkey, GitHub, Telegram): the admin is told.
	if d, ok := details.(map[string]any); ok && action == "auth.login_failed" && d["blocked"] == true {
		reason, _ := d["reason"].(string)
		h.lockedOut(ctx, targetID, reason)
	}
}

func (h *handlers) auditLine(ctx context.Context, e audit.Entry) {
	if err := audit.Write(ctx, h.d.Store.Q, h.d.Now(), e); err != nil {
		h.d.Log.Warn("audit write failed", "action", e.Action, "err", err)
	}
}
