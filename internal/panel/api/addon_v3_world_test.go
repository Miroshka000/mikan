package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/addons/bot/ask"
	"mikan/internal/panel/addons/bot/chats"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3alerts"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/support"
	"mikan/internal/panel/tglink"
	"mikan/internal/tgapi"
)

// The panel as it serves addons v3: the real API over PostgreSQL with the gate of
// internal/panel/app (v3store and v3auth), one installation the host runs on the bridge.
const (
	v3IID    = "inst1"
	v3Ref    = "acme/inst1"
	v3Digest = "sha256:build"
	v3Peer   = "172.30.0.5:40000"
	v3Other  = "172.30.0.9:40000"
	// v3SubBase is the address of the subscriptions with its secret path.
	v3SubBase = "https://203.0.113.10:21355/s"
	v3Node    = 1 // the node every slot of w.online is reported by
	// v3PublisherFP is the fingerprint of the publisher's key, in the one form of §2.3.
	v3PublisherFP = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"
)

var v3Start = time.Unix(1_800_000_000, 0)

type v3World struct {
	t        *testing.T
	st       *store.Store
	handler  http.Handler
	panel    huma.API
	host     *v3store.HostTable
	tokens   *v3auth.Tokens
	grants   *v3store.Grants
	users    *domain.Users
	billing  *billing.Service
	clock    atomic.Int64 // unix seconds: every request moves it on by one, past the rate's window
	cookie   string       // the admin's session
	csrf     string       // its CSRF token, for the admin's changes
	token    string       // the installation's mat_
	keyCount atomic.Int64
	online   atomic.Pointer[map[string]nodeapi.Online] // who the nodes report online, by slot name; nil: nobody
	uiDir    string                                    // where the files of the pages' bundles lie
	origins  *pageOrigins                              // the domains of the pages, none at first
	inbox    *inbox.Dispatcher
	control  *inbox.Control // a test that wants it runs it: it looks for news as it starts and when woken alone
	secrets  *v3secrets.Service
	gate     *AddonGate
	log      logged // what the panel logged
	runtimes *v3store.Runtimes
	support  *support.Service
	reviewer *settingsReviewer // the addon as its settings ask it
	settings *v3settings.Service
	methods  *v3pay.Service
	payInbox *inbox.Dispatcher            // the adapters of v3paytest poll this one, not inbox
	outside  *addonOutside                // what follows the admin's changes outside the database
	shelf    *addonShelf                  // what the catalog, the registry and the sources publish
	outbox   atomic.Pointer[tgapi.Outbox] // of the bot of the service; nil: it is off
	noPage   atomic.Bool                  // Telegram opens no Mini App: the panel has no trusted certificate
	alerts   *v3alerts.Service
	bot      atomic.Pointer[tgapi.Client] // asks Telegram of the chats and of its commands; nil: it is off
	holder   *holder.Holder
	handled  atomic.Int64 // the requests the middleware let on to their handlers
}

// newV3World is newBareV3World with the installation of install and its session.
func newV3World(t *testing.T, more ...func(w *v3World, d *Deps)) *v3World {
	t.Helper()
	w := newBareV3World(t, more...)
	w.install()
	w.token = w.session(v3Peer, v3Bootstrap(1))
	return w
}

// newBareV3World is the panel with its admin and no addon; more adds to what is behind its API.
func newBareV3World(t *testing.T, more ...func(w *v3World, d *Deps)) *v3World {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &v3World{t: t, st: st, reviewer: &settingsReviewer{verdict: inbox.Verdict{OK: true}}}
	w.clock.Store(v3Start.Unix())
	if err := domain.Seed(ctx, st, v3Start); err != nil {
		t.Fatal(err)
	}
	admin, err := st.Q.CreateAdmin(ctx, db.CreateAdminParams{Username: "admin", PasswordHash: "x", CreatedAt: v3Start.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessions(st.Q, w.now, nil)
	cookie, sess, err := sessions.Create(ctx, admin.ID, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	w.cookie, w.csrf = cookie, sess.CsrfToken
	w.handler = w.api(sessions, more)
	return w
}

func (w *v3World) now() time.Time { return time.Unix(w.clock.Load(), 0) }

// api is New with the gate app.addonsV3 wires.
func (w *v3World) api(sessions *auth.Sessions, more []func(w *v3World, d *Deps)) http.Handler {
	w.t.Helper()
	st := w.st
	pool := domain.NewPool(st, w.now)
	w.users = domain.NewUsers(st, pool, noChanges{}, w.now)
	set := settings.New(st.Q)
	limiter := v3auth.NewLimiter()
	log := slog.New(slog.NewTextHandler(&w.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	w.host = v3store.NewHostTable()
	feed := v3store.NewFeed(st)
	objects := v3auth.NewObjectResolver(v3auth.ObjectStores{Access: v3store.NewObjectAccess(st.Q),
		Subscriptions: v3store.NewSubscriptions(st.Q, w.now), Events: feed, Chats: v3store.NewChats(st.Q), Handles: v3store.NewHandles(st.Q)}, w.now)
	grantees := &inbox.TokenGrantees{}
	w.inbox = inbox.New(inbox.SystemClock{}, grantees, map[string]inbox.LaneSource{"events": inbox.NewEventLane(feed, objects, inbox.SystemClock{}, log)})
	w.t.Cleanup(w.inbox.Close)
	w.outside = &addonOutside{inbox: w.inbox}
	w.shelf = newAddonShelf(w.now)
	w.grants = v3store.NewGrants(w.outside.hooks(), w.host, w.now)
	keys, err := v3secrets.NewKeyring(strings.Repeat("0a", 32))
	if err != nil {
		w.t.Fatal(err)
	}
	w.secrets = v3secrets.NewService(keys, v3store.NewSecrets(st.Q, w.now))
	w.tokens = v3auth.NewTokens(v3store.NewInstalls(st.Q, w.host), w.grants, v3store.NewTokens(st), v3store.NewInteractions(st.Q), limiter, w.now)
	grantees.Tokens = w.tokens
	w.runtimes = v3store.NewRuntimes(st.Q)
	w.control = inbox.NewControl(w.inbox, w.runtimes, wokenClock{}, log)
	w.outside.control = w.control
	w.holder = holder.New(holder.Deps{Store: st, Settings: set, LinkCode: func(string) bool { return false }, Client: w.bot.Load, Log: log, Now: w.now})
	w.gate = &AddonGate{Peers: w.host, Tokens: w.tokens, Limits: limiter, Objects: objects, Idempotency: v3store.NewIdempotency(st.Q), Budgets: v3store.Budgets{}, Tx: st.Tx,
		Access: v3store.NewObjectAccess(st.Q), Journal: audit.Journal{}, Handles: v3store.NewHandles(st.Q),
		Inbox: w.inbox, Runtimes: w.runtimes}
	w.uiDir = filepath.Join(w.t.TempDir(), "ui")
	w.gate.UIBundles = v3store.NewUIBundles(st, w.uiDir, w.now)
	w.support = support.New(st, w.now, log)
	subBase := func(context.Context) string { return v3SubBase }
	w.alerts = v3alerts.New(v3alerts.Options{Store: st, Tell: func(context.Context, v3alerts.Notice) {}, Log: log, Now: w.now})
	w.settings = v3settings.New(st, w.grants, w.secrets, w.reviewer, w.now)
	w.payInbox = v3paytest.NewInbox()
	w.methods = v3pay.New(v3pay.Deps{Store: v3store.NewPayments(st.Q, w.host), Tx: st.Tx, Secrets: w.secrets, Inbox: w.payInbox, Log: log, Now: w.now})
	w.billing = billing.New(billing.Deps{Store: st, Settings: set, Users: w.users, Log: log, Now: w.now, MaxLinks: model.MaxLinks})
	index, installer := w.shelf.index(st.Q), w.installer()
	deps := Deps{
		Version: "test", Store: st, Settings: set, Sessions: sessions, Now: w.now, Log: log,
		Telegram: botpanel.New(botpanel.Deps{Backend: &botpanel.Local{Store: st, Settings: set, SubBase: subBase, MiniApp: func() bool { return !w.noPage.Load() }, Now: w.now},
			Outbox: w.outbox.Load, Log: log, Now: w.now}),
		IPLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), UserLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), TOTP: auth.NewTOTPGuard(),
		Users: w.users, Devices: domain.NewDevices(st, pool, noChanges{}, w.now), Pool: pool, Changes: noChanges{}, Packages: domain.NewPackages(st, w.now),
		Campaigns:  domain.NewCampaigns(st, w.now),
		Billing:    w.billing,
		SubBase:    subBase,
		Online:     w.liveOnline,
		NodeOnline: w.nodeOnline,
		AddonGate:  w.gate, AddonGrants: w.grants, AddonsV3: true, AddonSettings: w.settings, AddonPayments: w.methods,
		AddonPages: w.addonPages(set, log), Support: w.support,
		AddonInstalls: w.outside.installs(),
		AddonAlerts:   w.alerts,
		AddonMove:     v3migrate.NewDesk(v3migrate.NewMover(v3migrate.MoverDeps{Store: st, Log: log, Now: w.now}), nil),
		AddonQuestions: ask.New(ask.Deps{Store: st, Billing: w.billing, Bot: linksOutbox{w}, Told: w.users.Told, Log: log, Now: w.now,
			Links: tglink.New(tglink.Deps{Store: st, Settings: set, Users: w.users, Now: w.now})}),
		BotHolder:  w.holder,
		AddonChats: w.chatsOf(chats.Deps{Store: st, Settings: set, Grants: w.grants, Log: log, Now: w.now}),
		AddonIndex: index, AddonInstaller: installer, AddonSuccessors: v3migrate.NewSuccessors(st.Q, index, w.shelf.identities),
	}
	for _, add := range more {
		add(w, &deps)
	}
	handler, panel, err := newAPI(deps, w.middleware)
	if err != nil {
		w.t.Fatal(err)
	}
	w.panel = panel
	return handler
}

// middleware is the panel's own, counting in w.handled what it lets through.
func (w *v3World) middleware(h *handlers, ctx huma.Context, next func(huma.Context)) {
	h.middleware(ctx, func(ctx huma.Context) {
		w.handled.Add(1)
		next(ctx)
	})
}

// logged is a log a test reads.
type logged struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logged) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(b)
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// wokenClock is the system's clock whose timers never run.
type wokenClock struct{ inbox.SystemClock }

func (wokenClock) AfterFunc(time.Duration, func()) inbox.Timer { return noTimer{} }

type noTimer struct{}

func (noTimer) Stop() bool { return true }

// liveOnline is what the nodes report online now: the map w.online holds, nobody without one.
func (w *v3World) liveOnline() map[string]nodeapi.Online {
	if online := w.online.Load(); online != nil {
		return *online
	}
	return map[string]nodeapi.Online{}
}

// nodeOnline is liveOnline as the one node v3Node reports it.
func (w *v3World) nodeOnline() map[int64]map[string]nodeapi.Online {
	return map[int64]map[string]nodeapi.Online{v3Node: w.liveOnline()}
}

// v3Bootstrap is the host's bootstrap of an epoch; the last character carries no bits past
// the 256 of the secret, as base64url without padding wants.
func v3Bootstrap(epoch int) string {
	return v3auth.BootstrapPrefix + strings.Repeat(string(rune('A'+epoch)), v3auth.TokenChars-1) + "A"
}

// install adds the installation of its signed manifest from the registry with an empty grant
// and runs it in epoch 1. It writes the rows itself, so that a test of one rule gives itself any
// grant (grant); newContractWorld installs by the window of consent.
func (w *v3World) install() {
	installAddon(w.exec)
	w.run(1)
}

// installAddon writes the installation v3IID of v3Ref with a grant of nothing.
func installAddon(exec func(query string, args ...any)) {
	exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
		VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), convert_to($1, 'UTF8'), decode(repeat('00', 64), 'hex'), $2, '1.4.0', $3, 1)`,
		`{"ref": "`+v3Ref+`"}`, v3Ref, v3PublisherFP)
	exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT $1, ref, publisher_fp, 'community', 3, '1.4.0', $2, sha256, 'registry', 'running', 1, 1 FROM addon_manifests`, v3IID, v3Digest)
	exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
		SELECT iid, 'current', 1, 'active', $2, manifest_sha256, repeat('c', 64), 1 FROM addon_installs WHERE iid = $1`, v3IID, v3Digest)
}

// localManifest makes the installation the admin's own process local/tool of manifest; what its
// grant holds stays.
func (w *v3World) localManifest(manifest map[string]any) {
	w.t.Helper()
	body, err := json.Marshal(manifest)
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
		VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), convert_to($1, 'UTF8'), 'local/tool', '1.4.0', 1)`, string(body))
	w.exec(`UPDATE addon_installs SET ref = 'local/tool', publisher_fp = '', tier = 'local', source_kind = 'local',
		manifest_sha256 = encode(sha256(convert_to($1, 'UTF8')), 'hex')`, string(body))
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = encode(sha256(convert_to($1, 'UTF8')), 'hex')`, string(body))
}

// run is the host starting the container anew in epoch.
func (w *v3World) run(epoch int) {
	addr := netip.MustParseAddrPort(v3Peer).Addr()
	w.host.Run(v3IID, v3store.HostRuntime{Epoch: int64(epoch), RunningDigest: v3Digest, Addr: addr}, secure.SHA256Hex(v3Bootstrap(epoch)), "")
}

// grant is the admin's consent of step 5: permissions and segments, read on the next request.
func (w *v3World) grant(permissions map[string]v3store.StoredPermission, segments map[string]v3auth.Segment) {
	w.t.Helper()
	perms, err := json.Marshal(permissions)
	if err != nil {
		w.t.Fatal(err)
	}
	if segments == nil {
		segments = map[string]v3auth.Segment{}
	}
	segs, err := json.Marshal(segments)
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`UPDATE addon_grants_v3 SET permissions = $2, segments = $3, rev = rev + 1 WHERE iid = $1`, v3IID, string(perms), string(segs))
}

func (w *v3World) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// session is the handshake from peer: the token given, or "" with the test failed.
func (w *v3World) session(peer, bootstrap string) string {
	w.t.Helper()
	got := call(w.via(peer, true), http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+bootstrap)
	if got.status != http.StatusOK {
		w.t.Fatalf("handshake: %d %s", got.status, got.body)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(got.body), &out); err != nil {
		w.t.Fatal(err)
	}
	return out.Token
}

// via is the API reached from peer on the addon listener or the main one.
func (w *v3World) via(peer string, addonListener bool) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.clock.Add(1)
		r.RemoteAddr = peer
		if addonListener {
			r = r.WithContext(v3auth.WithAddonListener(r.Context()))
		}
		w.handler.ServeHTTP(rw, r)
	})
}

// addon calls the API as the installation with its token; a mutation gets a fresh key
// unless headers name one.
func (w *v3World) addon(method, path, body string, headers ...string) addonAnswer {
	headers = append([]string{"Authorization", bearerAccess + w.token}, headers...)
	if mutates(method) && !hasHeader(headers, idempotencyHeader) {
		headers = append(headers, idempotencyHeader, "k-"+strconv.FormatInt(w.keyCount.Add(1), 10))
	}
	got := call(w.via(v3Peer, true), method, path, body, headers...)
	wantLists(w.t, w.panel, method, path, got)
	return got
}

// admin calls the API as the admin's session on the main listener.
func (w *v3World) admin(method, path, body string, headers ...string) addonAnswer {
	headers = append([]string{"Cookie", auth.CookieName + "=" + w.cookie, "X-CSRF-Token", w.csrf}, headers...)
	got := call(w.via(v3Peer, false), method, path, body, headers...)
	wantLists(w.t, w.panel, method, path, got)
	return got
}

func hasHeader(headers []string, name string) bool {
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i] == name {
			return true
		}
	}
	return false
}

// addUser makes a subscription of the first seeded tariff with tags.
func (w *v3World) addUser(name string, tags ...string) int64 {
	w.t.Helper()
	tariffs, err := w.st.Q.ListTariffs(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	u, err := w.users.Create(context.Background(), domain.CreateInput{Name: name, Tags: tags, TariffID: tariffs[0].ID})
	if err != nil {
		w.t.Fatal(err)
	}
	return u.ID
}

// insertID runs an INSERT … RETURNING id.
func (w *v3World) insertID(query string, args ...any) int64 {
	w.t.Helper()
	var id int64
	if err := w.st.DB.QueryRowContext(context.Background(), query, args...).Scan(&id); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return id
}

// own records that the installation created the object (§4.7).
func (w *v3World) own(kind string, id int64) {
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source) VALUES ($1, $2, $3, 'own')`, v3IID, kind, strconv.FormatInt(id, 10))
}

// count is a query of one integer.
func (w *v3World) count(query string, args ...any) int64 {
	w.t.Helper()
	var n int64
	if err := w.st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return n
}

// The addons the contract tests publish in the registry of community addons, by the file of their
// manifest in contractFixtures.
const (
	contractFixtures = "../../../testdata/addons-v3/contract/"
	contractVersion  = "1.0.0"
	contractUpdate   = "1.1.0"

	laterMinor, laterFeature, laterParts, higherTier = "acme/later-minor", "acme/later-feature", "acme/later-parts", "acme/higher-tier"
)

// contractAsk is what the file of name says its addon asks: a manifest without what its release sets.
func contractAsk(t *testing.T, name string) v3trusttest.Doc {
	t.Helper()
	body, err := os.ReadFile(contractFixtures + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var doc v3trusttest.Doc
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	delete(doc, "_comment")
	return doc
}

// contractRegistry is the registry of the fixtures with the addons of the contract tests in it, each at
// contractVersion and v3Ref at contractUpdate as well, all of the publisher acme.
func contractRegistry(t *testing.T, now time.Time) v3trusttest.Release {
	t.Helper()
	r := v3trusttest.Registry(now)
	acme := r.Addons[slices.IndexFunc(r.Addons, func(a v3trusttest.Addon) bool { return a.Ref == v3trusttest.Referrals })].Keys
	asks := map[string]v3trusttest.Doc{}
	for _, ref := range []string{v3Ref, laterMinor, laterFeature, laterParts, higherTier} {
		versions := []v3trusttest.Version{{Version: contractVersion}}
		if ref == v3Ref {
			versions = append(versions, v3trusttest.Version{Version: contractUpdate})
		}
		r.Addons = append(r.Addons, v3trusttest.Addon{Ref: ref, Keys: acme, Versions: versions})
		asks[ref] = contractAsk(t, strings.TrimPrefix(ref, "acme/"))
	}
	r.Edit = func(kind, id string, doc v3trusttest.Doc) {
		if ref, _, ok := strings.Cut(id, "@"); ok && kind == "manifest" {
			maps.Copy(doc, asks[ref])
		}
	}
	return r
}

// newContractWorld is the panel whose admin installed v3Ref as he does: he saw the window of the signed
// version in the registry, made his choices (contractChoices) and approved it with his password. The
// host runs the build in epoch 1, and the addon has its session.
func newContractWorld(t *testing.T) *v3World {
	t.Helper()
	w := newBareV3World(t)
	w.giveOwnerCredentials()
	w.shelf.put(shelfRegistry, contractRegistry(t, w.now()))
	w.approveChoices(v3Ref, contractVersion, w.contractChoices())
	w.start(v3auth.SlotCurrent, 1)
	return w
}

// contractChoices are the admin's: he shows the addon the subscriptions of the first tariff alone, gives
// it two actions of users:moderate a day, the one tariff to sell and the prices in rubles, and no
// catalog:read.
func (w *v3World) contractChoices() string {
	return fmt.Sprintf(`{"denied": ["catalog:read"], "scopes": {
		"users:read": {"objects": "segment", "segment": {"tariffs": [%[1]d]}},
		"users:moderate": {"limits": {"actions_per_day": 2}},
		"users:create": {"lists": {"tariffs": [%[1]d]}},
		"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 10000, "max": 50000}}}}}}`, w.firstTariff())
}

// firstTariff is the tariff of the subscriptions of addUser.
func (w *v3World) firstTariff() int64 {
	return w.count(`SELECT id FROM tariffs ORDER BY sort, id LIMIT 1`)
}

// choose is the window of version of ref with the admin's choices.
func (w *v3World) choose(ref, version, choices string) addonAnswer {
	return w.admin(http.MethodPost, marketPath(ref, "consent"), fmt.Sprintf(`{"version": %q, "choices": %s}`, version, choices))
}

// approveChoices approves version of ref by the window with choices, and gives the installation.
func (w *v3World) approveChoices(ref, version, choices string) AddonInstallView {
	w.t.Helper()
	seen := w.choose(ref, version, choices)
	if seen.status != http.StatusOK {
		w.t.Fatalf("the window of %s %s: %d %s", ref, version, seen.status, seen.body)
	}
	more := `, "ack": true, "choices": ` + choices + `, ` + strings.Trim(w.credentials(""), "{}")
	got := w.approveHash(ref, version, decoded[v3consent.ConsentWindow](w.t, seen).ConsentSHA256, more)
	if got.status != http.StatusOK {
		w.t.Fatalf("the approval of %s %s: %d %s", ref, version, got.status, got.body)
	}
	return decoded[AddonInstallView](w.t, got)
}

// start has the host start the build of slot in epoch, and the addon take its session there.
func (w *v3World) start(slot v3auth.GrantSlot, epoch int) {
	w.t.Helper()
	g, ok := w.grantSlot(v3IID, string(slot))
	if !ok {
		w.t.Fatalf("%s has no %s", v3IID, slot)
	}
	w.host.Run(v3IID, v3store.HostRuntime{Epoch: int64(epoch), RunningDigest: g.Digest, ManifestSHA256: g.ManifestSha256,
		Addr: netip.MustParseAddrPort(v3Peer).Addr()}, secure.SHA256Hex(v3Bootstrap(epoch)), "")
	w.token = w.session(v3Peer, v3Bootstrap(epoch))
}
