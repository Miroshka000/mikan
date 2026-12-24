package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/acme"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3net"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tlscert"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// The two installations of a bot world, by iid: the official bot from the catalog and an addon from the
// registry of the community.
const (
	officialBot  = OfficialBot
	communityBot = "helper"
)

const (
	// realBotToken is the service bot's own, which no addon may see.
	realBotToken = "123456:REAL-token-of-the-service-bot"
	// botWorldKey is the fingerprint of a publisher's key.
	botWorldKey = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"
	// botPatience is how long a test waits for what is to come at once.
	botPatience = 10 * time.Second
)

// botWorldBridge is the addons' bridge of the server the panel of a bot world runs on.
var botWorldBridge = v3host.Bridge{Subnet: "172.30.0.0/24", Gateway: "172.30.0.1", Stub: "172.30.0.254", ListenPort: 9311, EgressPort: 9312}

// botWorld is the whole of a service with a bot, for tests of what holds it: the panel of world.json as
// NewPanel wires it with addons v3 on, the Bot API it talks to, and two installations that reach its
// addon listener over HTTP. One of them holds the bot. Its clock stands at the world's now until the
// test moves it (harness.advance); the waits are of real time.
type botWorld struct {
	*harness
	ctx     context.Context
	world   worldFile
	lang    string
	users   *domain.Users
	devices *domain.Devices
	tg      *telegram.Server
	addons  map[string]*botAddonProcess // by iid
	data    string                      // the panel's data directory
	options func(*Options)              // what a test starts the panel with besides, nil for nothing
	stop    func()                      // ends what run started, and waits for it
	// botLimits pace what the bot sends to the panel: unpaced unless a test says otherwise.
	botLimits tgapi.Limits
	// limited: Telegram holds the bot to its own limits.
	limited bool
}

// botAddonProcess is an installation in its container: an address of its own on the bridge, and there
// the credentials the host gave it.
type botAddonProcess struct {
	t   *testing.T
	iid string
	// url is the panel as the process reaches it, MIKAN_API and MIKAN_BOT_API at once.
	url string
	// bootstrapFile is the file with bootstrap, and the token of the bot is beside it, as the SDK
	// reads them (addon.WithBootstrapFile).
	bootstrapFile       string
	bootstrap, botToken string
	epoch               int64 // the host started it in, of its credentials
	manifest            []byte
	addr                netip.Addr // on the bridge
	socket              net.Listener
	http                *http.Client
	access              string // of the session, "" before the first call of the API
	key                 string // the Idempotency-Key of its calls, "" for none
}

// newBotWorld starts the world in lang, "ru" or "en", with the bot held by holderIID, officialBot or
// communityBot. Both installations have the rights of the official bot (spec.OfficialBotCeiling), the bot
// itself as far as its manifest asks for them, with the budgets of their tiers; but bot:holder and what
// goes with it is the holder's alone. with changes what the world is made of before its panel starts.
func newBotWorld(t *testing.T, lang, holderIID string, with ...func(*botWorld)) *botWorld {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	w := &botWorld{ctx: ctx, world: readWorld(t), lang: lang, botLimits: unpaced}
	w.harness = &harness{t: t, now: w.world.Now}
	v3net.Set(netip.MustParsePrefix(botWorldBridge.Subnet))
	t.Cleanup(func() { v3net.Set(netip.Prefix{}) })
	w.addons = map[string]*botAddonProcess{officialBot: w.process(officialBot, 5), communityBot: w.process(communityBot, 6)}
	w.data = t.TempDir()
	for _, f := range with {
		f(w)
	}
	w.hostSays()
	w.tg = telegram.New(telegram.Config{Token: realBotToken, Now: func() time.Time { return w.clock() }, Limited: w.limited})
	api := httptest.NewServer(w.tg)
	t.Cleanup(api.Close)
	certs := w.trustedCert(w.data)
	w.harness = newHarness(t, func(o *Options) {
		o.AddonsV3, o.DataDir, o.TelegramAPI, o.TelegramLimits, o.Certs = true, w.data, api.URL, unpaced, certs
		if w.options != nil {
			w.options(o)
		}
	})
	w.setNow(w.world.Now)

	w.fill()
	w.install(officialBot, "getmikan/"+officialBot, spec.TierOfficial, "catalog", holderIID)
	w.install(communityBot, "acme/"+communityBot, spec.TierCommunity, "registry", holderIID)
	w.must(settings.Set(ctx, w.p.Settings, holder.SlotKey, holderIID))
	_, err := w.p.Apply(ctx)
	w.must(err)
	w.run()
	return w
}

// trustedCert is the certificate manager of a panel whose certificate a CA has issued for the address of
// world.json: Telegram opens the Mini App there.
func (w *botWorld) trustedCert(data string) *acme.Manager {
	w.t.Helper()
	base, err := url.Parse(w.world.SubBase)
	w.must(err)
	cert, key := testCert(w.t, base.Hostname(), w.now.AddDate(1, 0, 0))
	dir := filepath.Join(data, "tls", "acme")
	w.must(os.MkdirAll(dir, 0o755))
	w.must(os.WriteFile(filepath.Join(dir, "cert.pem"), []byte(cert), 0o600))
	w.must(os.WriteFile(filepath.Join(dir, "key.pem"), []byte(key), 0o600))
	// The panel's own store is not there yet: the address comes from another.
	st, err := storetest.Open(w.ctx, w.t.TempDir())
	w.must(err)
	defer st.Close()
	set := settings.New(st.Q)
	w.must(settings.Set(w.ctx, set, settings.KeyDomain, base.Hostname()))
	certs := acme.New(data, &tlscert.Holder{}, nil, set, slog.New(slog.DiscardHandler), func() time.Time { return w.world.Now })
	certs.Load(w.ctx)
	return certs
}

// must fails the test for an error of the world's own work.
func (w *botWorld) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// fill makes the panel the one of world.json.
func (w *botWorld) fill() {
	w.t.Helper()
	pool := domain.NewPool(w.st, w.clock)
	w.users, w.devices = domain.NewUsers(w.st, pool, noChanges{}, w.clock), domain.NewDevices(w.st, pool, noChanges{}, w.clock)
	w.settings()
	w.tariffs()
	w.must(domain.Seed(w.ctx, w.st, w.now))
	w.packages()
	w.subscriptions()
	for _, a := range w.world.Adapters {
		_, err := w.p.Billing.SetAddonConfig(w.ctx, a.ID, true, nil)
		w.must(err)
	}
}

// process is the installation iid at the address host of the bridge, with the credentials of its first
// epoch and a socket of the panel's that takes every connection for one from that address.
func (w *botWorld) process(iid string, host byte) *botAddonProcess {
	w.t.Helper()
	a := &botAddonProcess{t: w.t, iid: iid, addr: netip.AddrFrom4([4]byte{172, 30, 0, host}), http: &http.Client{Transport: &http.Transport{}},
		manifest: fmt.Appendf(nil, `{"iid":%q}`, iid)}
	a.startOver()
	w.t.Cleanup(a.http.CloseIdleConnections)
	dir := w.t.TempDir()
	a.bootstrapFile = filepath.Join(dir, "bootstrap")
	w.must(os.WriteFile(a.bootstrapFile, []byte(a.bootstrap), 0o600))
	w.must(os.WriteFile(filepath.Join(dir, "bot_token"), []byte(a.botToken), 0o600))
	a.socket = bridgeSocket{Listener: anyPort(w.t), from: a.addr}
	a.url = "http://" + a.socket.Addr().String()
	return a
}

// startOver gives a the credentials of its next epoch.
func (a *botAddonProcess) startOver() {
	a.epoch++
	secret := strings.Repeat(strings.ToUpper(a.iid[:1]), v3auth.TokenChars-2) + strconv.FormatInt(a.epoch%10, 10) + "A"
	a.bootstrap, a.botToken = v3auth.BootstrapPrefix+secret, "7"+v3auth.BotTokenMarker+secret
}

// build is the digest of the image of a.
func (a *botAddonProcess) build() string { return "sha256:" + secure.SHA256Hex("image of "+a.iid) }

// hostSays writes state.json of the server's host into the data directory of the panel: the payment
// adapters of protocol 1, and the installations of protocol 3 running. It gives a bot token to both:
// that one alone holds the bot is for the panel to see to.
func (w *botWorld) hostSays() {
	w.t.Helper()
	installs := map[string]v3host.StateInstall{}
	for iid, a := range w.addons {
		installs[iid] = v3host.StateInstall{Runtime: v3host.RuntimeTypeContainer, UID: 70000 + uint32(a.addr.As4()[3]), Addr: a.addr.String(), Epoch: a.epoch,
			Digest: a.build(), ManifestSHA256: secure.SHA256Hex(string(a.manifest)), BootstrapSHA256: secure.SHA256Hex(a.bootstrap),
			BotTokenSHA256: secure.SHA256Hex(a.botToken), Status: "running"}
	}
	state, err := json.Marshal(struct {
		addons.State
		HostFeatures []string                       `json:"host_features"`
		Bridge       v3host.Bridge                  `json:"bridge"`
		Installs     map[string]v3host.StateInstall `json:"installs"`
	}{addons.State{Adapters: w.adapters()}, []string{"addons-v3"}, botWorldBridge, installs})
	w.must(err)
	w.hostWrites(v3host.StateFile, state)
}

// hostWrites writes a file of the host's whole, as the host does: the panel may be reading.
func (w *botWorld) hostWrites(name string, content []byte) {
	w.t.Helper()
	file := filepath.Join(w.data, addonHostDir, filepath.FromSlash(name))
	w.must(os.MkdirAll(filepath.Dir(file), 0o755))
	w.must(os.WriteFile(file+".tmp", content, 0o600))
	w.must(os.Rename(file+".tmp", file))
}

// install writes iid down in the panel and approves the build the host runs of it.
func (w *botWorld) install(iid, ref string, tier spec.Tier, source, holderIID string) {
	w.t.Helper()
	a := w.addons[iid]
	manifest := secure.SHA256Hex(string(a.manifest))
	permissions := addonauth.Grant{}
	asked := spec.OfficialBotCeiling
	if iid == officialBot {
		asked = w.asksOf(botManifest(w.t))
	}
	settled, _ := spec.Cap(asked, spec.OfficialBotCeiling, tier)
	for _, p := range settled {
		if iid != holderIID && (p.Scope == "bot:holder" || slices.Contains(spec.Scopes[p.Scope].Requires, "bot:holder")) {
			continue
		}
		given := addonauth.Permission{Limits: p.Limits}
		if p.Objects != "" {
			given.Objects = []addonauth.Selector{addonauth.Selector(p.Objects)}
		}
		for _, f := range p.Fields {
			given.Fields = append(given.Fields, addonauth.FieldClass(f))
		}
		permissions[p.Scope] = given
	}
	w.must(w.st.Tx(w.ctx, func(q *db.Queries) error {
		if err := q.AddAddonManifest(w.ctx, db.AddAddonManifestParams{Sha256: manifest, Body: a.manifest, Sig: make([]byte, 64), Ref: ref, Version: "3.0.0",
			PublisherFp: botWorldKey, CreatedAt: w.now.Unix()}); err != nil {
			return err
		}
		if err := q.AddAddonInstall(w.ctx, db.AddAddonInstallParams{Iid: iid, Ref: ref, PublisherFp: botWorldKey, Tier: string(tier), Version: "3.0.0",
			Digest: a.build(), SourceKind: source, ManifestSha256: manifest, At: w.now.Unix()}); err != nil {
			return err
		}
		_, err := w.p.AddonGrants.Approve(w.ctx, q, v3auth.Approval{IID: iid, Slot: v3auth.SlotCurrent, Grant: v3auth.GrantRecord{
			Digest: a.build(), ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: permissions, ContactsWindowDays: 30}})
		return err
	}))
}

// run starts what the panel does by itself of addons v3 and the bot, and its addon listener; both stop
// with the test, which then fails if the bot called a method the fake does not know.
func (w *botWorld) run() {
	w.t.Helper()
	sockets := map[netip.AddrPort]net.Listener{}
	var addrs []netip.AddrPort
	for _, a := range w.addons {
		addr := netip.MustParseAddrPort(a.socket.Addr().String())
		addrs, sockets[addr] = append(addrs, addr), a.socket
	}
	server := w.p.addonServer(addrs)
	server.listen = func(_ context.Context, addr netip.AddrPort) (net.Listener, error) { return sockets[addr], nil }
	workers := append([]func(context.Context){w.p.Gateway.Run, func(ctx context.Context) {
		if err := server.run(ctx); err != nil {
			w.t.Errorf("the addon listener: %v", err)
		}
	}}, w.p.addonV3Workers...)
	ctx, cancel := context.WithCancel(w.ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAll(ctx, workers...)
	}()
	w.stop = func() {
		cancel()
		<-stopped
	}
	w.t.Cleanup(func() {
		w.stop()
		if unknown := w.tg.Unknown(); len(unknown) > 0 {
			w.t.Errorf("the fake Telegram does not know %q", unknown)
		}
	})
	for deadline := time.Now().Add(botPatience); !w.p.Gateway.Status().Running; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Fatalf("the bot does not run: %+v", w.p.Gateway.Status())
		}
	}
}

// person is the account name of world.json as Telegram knows it.
func (w *botWorld) person(name string) telegram.Person {
	w.t.Helper()
	a := w.account(name)
	return telegram.Person{ID: a.ID, Username: a.Username, FirstName: a.FirstName}
}

// bridgeSocket is a socket of the test's whose clients are at an address of the bridge, which no test
// can call from.
type bridgeSocket struct {
	net.Listener
	from netip.Addr
}

func (s bridgeSocket) Accept() (net.Conn, error) {
	conn, err := s.Listener.Accept()
	if err != nil {
		return nil, err
	}
	port := uint16(conn.RemoteAddr().(*net.TCPAddr).Port)
	return bridgeConn{Conn: conn, from: net.TCPAddrFromAddrPort(netip.AddrPortFrom(s.from, port))}, nil
}

type bridgeConn struct {
	net.Conn
	from net.Addr
}

func (c bridgeConn) RemoteAddr() net.Addr { return c.from }

// post sends body as JSON to path of the panel and gives the answer's status and body.
func (a *botAddonProcess) post(path, authorization string, body any) (int, []byte) {
	a.t.Helper()
	headers := map[string]string{}
	if authorization != "" {
		headers["Authorization"] = authorization
	}
	return a.request(http.MethodPost, path, headers, body)
}

// request is post with any method and headers; a nil body is none.
func (a *botAddonProcess) request(method, path string, headers map[string]string, body any) (int, []byte) {
	a.t.Helper()
	status, answer, err := a.try(method, path, headers, body)
	if err != nil {
		a.t.Fatalf("%s: %v", a.iid, err)
	}
	return status, answer
}

// try is request for a goroutine of the test's, which may not end the test.
func (a *botAddonProcess) try(method, path string, headers map[string]string, body any) (int, []byte, error) {
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return 0, nil, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*botPatience)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, a.url+path, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	if a.key != "" {
		r.Header.Set("Idempotency-Key", a.key)
	}
	resp, err := a.http.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	return resp.StatusCode, answer, err
}

// botAnswer is an answer of the Bot API as a framework reads it.
type botAnswer struct {
	Status      int             `json:"-"`
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
}

// bot calls method of the Bot API with the installation's bot token.
func (a *botAddonProcess) bot(method string, params map[string]any) botAnswer {
	a.t.Helper()
	status, raw := a.post("/bot"+a.botToken+"/"+method, "", params)
	answer := botAnswer{Status: status}
	if err := json.Unmarshal(raw, &answer); err != nil {
		a.t.Fatalf("%s: %s is not answered as the Bot API does: %d %s", a.iid, method, status, raw)
	}
	return answer
}

// api posts body to path of /api/v1 in the session of the installation.
func (a *botAddonProcess) api(path string, body any) (int, []byte) {
	a.t.Helper()
	return a.post(path, a.session(), body)
}

// session is the Authorization of the installation's session, which the first call opens.
func (a *botAddonProcess) session() string {
	a.t.Helper()
	if a.access == "" {
		status, raw := a.post("/api/v1/addon/session", v3auth.BootstrapScheme+a.bootstrap, map[string]any{"sdk": "go", "addon_api": []string{"3.0"}})
		var session struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(raw, &session); err != nil || status != http.StatusOK || session.Token == "" {
			a.t.Fatalf("%s: the handshake: %d %s", a.iid, status, raw)
		}
		a.access = session.Token
	}
	return v3auth.AccessScheme + a.access
}

// botUpdate is an update as the holder reads it.
type botUpdate struct {
	ID      int64 `json:"update_id"`
	Message struct {
		Text string `json:"text"`
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
	} `json:"message"`
	Mikan struct {
		Account     string `json:"account"`
		Interaction string `json:"interaction"`
	} `json:"mikan"`
}

// A subscriber's /start goes to whoever holds the bot by getUpdates, and the answer through the proxy to
// the subscriber, with the subscription's address where the holder wrote a placeholder. The other
// installation of the same panel gets none of it: neither by the Bot API nor in its inbox.
func TestBotWorldStartReachesTheHolderAlone(t *testing.T) {
	for holds, other := range map[string]string{officialBot: communityBot, communityBot: officialBot} {
		t.Run(holds, func(t *testing.T) {
			w := newBotWorld(t, "en", holds)
			anna := w.person("anna")
			w.tg.Say(anna, "/start")

			answer := w.addons[holds].bot("getUpdates", map[string]any{"timeout": botPatience.Seconds()})
			var updates []botUpdate
			if err := json.Unmarshal(answer.Result, &updates); err != nil || len(updates) != 1 {
				t.Fatalf("getUpdates: %+v, %v", answer, err)
			}
			got := updates[0]
			if got.Message.Text != "/start" || got.Message.Chat.ID != anna.ID || got.Mikan.Account == "" || got.Mikan.Interaction == "" {
				t.Errorf("the update is %+v", got)
			}
			const text = "Your link: {{mikan:sub_link}}"
			answer = w.addons[holds].bot("sendMessage", map[string]any{"chat_id": anna.ID, "text": text})
			if !answer.OK || !strings.Contains(string(answer.Result), "{{mikan:sub_link}}") || strings.Contains(string(answer.Result), w.world.SubBase) {
				t.Errorf("sendMessage: %+v", answer)
			}
			sent := w.tg.Messages(anna.ID)
			if len(sent) == 0 || !strings.HasPrefix(fmt.Sprint(sent[len(sent)-1]["text"]), "Your link: "+w.world.SubBase+"/") {
				t.Errorf("the subscriber has %v", sent)
			}

			if answer := w.addons[other].bot("getUpdates", nil); answer.OK || answer.Status != http.StatusForbidden || answer.Result != nil {
				t.Errorf("getUpdates of %s: %+v", other, answer)
			}
			status, inbox := w.addons[other].api("/api/v1/addon/inbox/poll", map[string]any{"lanes": []string{"events", "interactive"}, "max": 100, "wait_ms": 0})
			if status != http.StatusOK || strings.TrimSpace(string(inbox)) != `{"items":[]}` {
				t.Errorf("the inbox of %s: %d %s", other, status, inbox)
			}
			var strayed int
			w.must(w.st.DB.QueryRowContext(w.ctx, `SELECT count(*) FROM addon_updates WHERE holder_iid IS DISTINCT FROM $1`, holds).Scan(&strayed))
			if strayed != 0 {
				t.Errorf("%d updates are kept for others than %s", strayed, holds)
			}
		})
	}
}
