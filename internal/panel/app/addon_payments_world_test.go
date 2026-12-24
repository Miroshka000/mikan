package app

import (
	"bytes"
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/dnstest"
	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

const (
	shopIID  = "yookassa"
	shopID   = "500100"
	shopKey  = "test_the-key-of-the-shop-made-up-for-the-tests"
	shopLane = "payments"
	// providerHost is the provider's API and strangerHost a server of somebody else's:
	// httptest's certificate has *.example.com.
	providerHost, strangerHost = "api.example.com", "other.example.com"
	// providerIP is an address the provider sends its notifications from, senderIP any other.
	providerIP, senderIP = "185.71.76.9", "198.51.100.7"

	// checkoutPage is where the pages of the invoices are.
	checkoutPage = "https://yoomoney.ru/checkout/"

	shopListener = "172.30.0.1:9311"
	shopPeer     = "172.30.0.5"
)

// payWorld is a panel that sells through the adapter of a test: the listener of the addons, the inbox,
// net/fetch by the policy of egress, the secrets and the till are the panel's own, over PostgreSQL.
type payWorld struct {
	*harness
	log      logLines
	options  Options
	provider *payProvider
	// can are the capabilities the adapter's manifest declares.
	can  []string
	stop func() // ends the panel's worker
	plan db.Tariff
}

// newPayWorld has the adapter installed and run by the host, and a plan on sale. Nothing is saved in the
// adapter's form.
func newPayWorld(t *testing.T, with ...func(*Options)) *payWorld {
	t.Helper()
	w := newUnsoldWorld(t, with...)
	w.sell()
	return w
}

// newRefundWorld is newPayWorld with an adapter that gives money back, as the official one does.
func newRefundWorld(t *testing.T) *payWorld {
	t.Helper()
	w := startPayWorld(t, []string{"webhook", "receipt_email", "refund"})
	w.sell()
	return w
}

// newTill is a panel with the token of its bot and the adapter polling: nothing is on sale, selling is
// off and the adapter's form empty.
func newTill(t *testing.T, with ...func(*Options)) (*payWorld, *payAdapter) {
	t.Helper()
	w := newUnsoldWorld(t, with...)
	if err := settings.Set(context.Background(), w.p.Settings, tgate.KeyToken, tgToken); err != nil {
		t.Fatal(err)
	}
	return w, w.newAdapter().start()
}

// newUnsoldWorld is newPayWorld with nothing on sale: the admin is signed in, and the panel has its
// address and its first plans.
func newUnsoldWorld(t *testing.T, with ...func(*Options)) *payWorld {
	t.Helper()
	return startPayWorld(t, []string{"webhook", "receipt_email"}, with...)
}

// startPayWorld is newUnsoldWorld with an adapter whose capabilities are can.
func startPayWorld(t *testing.T, can []string, with ...func(*Options)) *payWorld {
	t.Helper()
	w := emptyTill(t, can, with...)
	w.install()
	w.run()
	w.open()
	return w
}

// emptyTill is a panel by the provider of the test, with no adapter and nobody signed in.
func emptyTill(t *testing.T, can []string, with ...func(*Options)) *payWorld {
	t.Helper()
	w := &payWorld{provider: newPayProvider(t), can: can, stop: func() {}}
	w.harness = newHarness(t, func(o *Options) {
		// The addon's requests are counted by the second, so the clock goes.
		o.Now, o.TelegramAPI, o.Log = time.Now, "http://127.0.0.1:1", w.log.newLogger()
		o.AddonsV3, o.AddonKeys, o.EgressPolicy, o.AddonsSubnet = true, addonKeys(t, "0a"), t.TempDir(), netip.MustParsePrefix("172.30.0.0/24")
		o.fetchAllowed, o.fetchRoots = netip.Addr.IsLoopback, w.provider.roots
		for _, f := range with {
			f(o)
		}
		w.options = *o
	})
	t.Cleanup(func() { w.stop() })
	return w
}

// install puts the official adapter into the database with the provider of the test in place of its own.
func (w *payWorld) install() {
	w.t.Helper()
	v3paytest.Install(w.t, w.st, shopIID)
	manifest := w.manifest()
	manifest["version"] = "3.0.1" // a version has one manifest, and 3.0.0 is there
	body, err := json.Marshal(manifest)
	if err != nil {
		w.t.Fatal(err)
	}
	sum := v3paytest.Store(w.t, w.st, body)
	w.exec(`UPDATE addon_installs SET version = '3.0.1', manifest_sha256 = $1`, sum)
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, sum)
}

// manifest is that of the official adapter, by the provider of the test.
func (w *payWorld) manifest() map[string]any {
	w.t.Helper()
	var manifest map[string]any
	body := bytes.ReplaceAll(v3paytest.Manifest(w.t, shopIID), []byte("api.yookassa.ru"), []byte(providerHost))
	if err := json.Unmarshal(body, &manifest); err != nil {
		w.t.Fatal(err)
	}
	manifest["egress"] = []any{map[string]any{"host": providerHost, "ports": []int{w.provider.port}}}
	manifest["contributes"].(map[string]any)["payment"].(map[string]any)["capabilities"] = w.can
	return manifest
}

// run has the host tell the panel of the adapter, and waits until the policy of egress lets it out.
func (w *payWorld) run() {
	w.t.Helper()
	w.p.AddonHost.Sync(map[string]v3store.HostEntry{shopIID: {BootstrapSHA256: secure.SHA256Hex(shopBootstrap()),
		HostRuntime: v3store.HostRuntime{Epoch: 1, RunningDigest: v3paytest.Digest, Addr: netip.MustParseAddr(shopPeer)}}})
	ctx, cancel := context.WithCancel(context.Background())
	var keeper sync.WaitGroup
	keeper.Go(func() { w.p.addonEgress.Run(ctx) })
	p := w.p
	w.stop = func() {
		p.closeAddonPolls()
		cancel()
		keeper.Wait()
	}
	w.letOut()
	// The port of the test's provider is open by egress, which no official adapter has: theirs is this one,
	// by payment.api_hosts.
	if _, code := w.p.addonEgress.Policy().Allow(shopIID, providerHost, 443); code != egress.CodeOK {
		w.t.Fatalf("the provider by the api_hosts of the manifest: %s", code)
	}
}

// letOut waits until the policy of egress lets the adapter to its provider.
func (w *payWorld) letOut() {
	w.t.Helper()
	w.until("the policy of egress", func() bool {
		_, code := w.p.addonEgress.Policy().Allow(shopIID, providerHost, w.provider.port)
		return code == egress.CodeOK
	})
}

// restart stops the panel and starts it anew on the same database, with the master key of digits.
func (w *payWorld) restart(digits string) {
	w.t.Helper()
	w.stop()
	w.options.AddonKeys = addonKeys(w.t, digits)
	p, err := NewPanel(w.st, w.options)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := p.Apply(context.Background()); err != nil {
		w.t.Fatal(err)
	}
	w.p, w.ts = p, httptest.NewTLSServer(p.Handler)
	w.t.Cleanup(w.ts.Close)
	w.run()
}

// open gives the panel its first plans and its address, and signs the admin in.
func (w *payWorld) open() {
	w.t.Helper()
	ctx := context.Background()
	if err := domain.Seed(ctx, w.st, time.Now()); err != nil {
		w.t.Fatal(err)
	}
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355} {
		if err := settings.Set(ctx, w.p.Settings, k, v); err != nil {
			w.t.Fatal(err)
		}
	}
	if resp, _ := w.login(password, ""); resp.StatusCode != http.StatusOK {
		w.t.Fatal("login")
	}
}

// sell has the panel sell one plan.
func (w *payWorld) sell() {
	w.t.Helper()
	w.putOnSale()
	w.admin(http.MethodPatch, "/payments/settings", map[string]any{"enabled": true})
}

// putOnSale prices a plan; selling stays as it is.
func (w *payWorld) putOnSale() {
	w.t.Helper()
	ctx := context.Background()
	plans, err := w.st.Q.ListTariffs(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	w.plan, err = w.st.Q.UpdateTariff(ctx, db.UpdateTariffParams{Name: "Month", TrafficLimit: plans[1].TrafficLimit, DurationDays: 30, DeviceLimit: plans[1].DeviceLimit,
		ResetStrategy: plans[1].ResetStrategy, PriceRub: sql.NullInt64{Int64: 19900, Valid: true}, OnSale: 1, ID: plans[1].ID})
	if err != nil {
		w.t.Fatal(err)
	}
}

// enable saves the shop with its key in the adapter's form and switches the method on.
func (w *payWorld) enable() {
	w.t.Helper()
	w.admin(http.MethodPut, "/addon-installs/"+shopIID+"/settings", map[string]any{"rev": 0,
		"values": map[string]any{"shop_id": shopID}, "secrets": map[string]any{"secret_key": shopKey}})
	w.admin(http.MethodPatch, "/payment-methods/"+shopIID, map[string]any{"enabled": true})
}

// admin is a request of the admin's, which the panel is to carry out.
func (w *payWorld) admin(method, path string, body any) []byte {
	w.t.Helper()
	resp, answer := w.do(method, "/"+adminPath+"/api/v1"+path, body, map[string]string{"X-CSRF-Token": w.csrf})
	if resp.StatusCode != http.StatusOK {
		w.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, answer)
	}
	return answer
}

// shopMethod is the method as the admin sees it.
type shopMethod struct {
	Available  bool   `json:"available"`
	Reason     string `json:"reason"`
	WebhookURL string `json:"webhook_url"`
}

func (w *payWorld) method() shopMethod {
	w.t.Helper()
	var list struct{ Items []shopMethod }
	body := w.admin(http.MethodGet, "/payment-methods", nil)
	if err := json.Unmarshal(body, &list); err != nil || len(list.Items) != 1 {
		w.t.Fatalf("the methods: %s", body)
	}
	return list.Items[0]
}

// offered: a buyer may pick the method now.
func (w *payWorld) offered() bool {
	return slices.Contains(w.p.Billing.Available(context.Background()).Addons, shopIID)
}

// buy is an invoice for the plan the bot asks for in the name of the account tg.
func (w *payWorld) buy(tg int64) db.Payment {
	w.t.Helper()
	p, err := w.p.Billing.Invoice(context.Background(), billing.InvoiceRequest{TgID: tg, TariffID: w.plan.ID, Provider: billing.AddonPrefix + shopIID})
	if err != nil {
		w.t.Fatal(err)
	}
	if want := checkoutPage + p.ExternalID.String; p.Status != billing.PaymentPending || p.PayUrl != want {
		w.t.Fatalf("the invoice %+v, want one to be paid at %s", p, want)
	}
	return p
}

// notify is the provider's notification of the invoice ext, from the address ip.
func (w *payWorld) notify(ext, ip string, header map[string]string) *httptest.ResponseRecorder {
	return w.notifyAt(w.webhookURL(), ext, ip, header)
}

// notifyAt is notify at another address of the panel's webhooks.
func (w *payWorld) notifyAt(webhook, ext, ip string, header map[string]string) *httptest.ResponseRecorder {
	at, err := url.Parse(webhook)
	if err != nil {
		w.t.Error(err)
		return httptest.NewRecorder()
	}
	r := httptest.NewRequest(http.MethodPost, at.Path, bytes.NewReader(noticeOf(ext)))
	r.RemoteAddr = ip + ":40000"
	for k, v := range header {
		r.Header.Set(k, v)
	}
	got := httptest.NewRecorder()
	w.p.Handler.ServeHTTP(got, r)
	return got
}

func (w *payWorld) webhookURL() string {
	return w.p.Billing.AddonWebhookURL(context.Background(), shopIID, "")
}

func noticeOf(ext string) []byte { return []byte(`{"id":"` + ext + `"}`) }

// sold fails the test unless p is applied and its buyer has one subscription of it.
func (w *payWorld) sold(p db.Payment) {
	w.t.Helper()
	if n := w.count(`SELECT count(*) FROM payments p JOIN tg_links l ON l.user_id = p.user_id AND l.tg_id = p.tg_id WHERE p.id = $1 AND p.status = $2`, p.ID, billing.PaymentApplied); n != 1 {
		w.t.Errorf("the payment %d is not applied", p.ID)
	}
	if n := w.count(`SELECT count(*) FROM tg_links WHERE tg_id = $1`, p.TgID); n != 1 {
		w.t.Errorf("the buyer has %d subscriptions", n)
	}
}

func (w *payWorld) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

func (w *payWorld) count(query string, args ...any) (n int64) {
	w.t.Helper()
	if err := w.st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (w *payWorld) until(what string, done func() bool) {
	w.t.Helper()
	for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("not there in time: %s", what)
		}
	}
}

// wantNoKey fails the test when the key is in what the adapter got, in the log, in a table of what the
// panel writes down or in an answer of the API, in any form an echo gives it.
func (w *payWorld) wantNoKey(a *payAdapter) {
	w.t.Helper()
	places := map[string]string{"the adapter": a.seen(), "the log": w.log.String()}
	for _, table := range []string{"audit_log", "payments", "addon_egress_log", "addon_settings_v3", "addon_events"} {
		var rows string
		if err := w.st.DB.QueryRowContext(context.Background(), `SELECT coalesce(string_agg(x::TEXT, ' '), '') FROM `+table+` x`).Scan(&rows); err != nil {
			w.t.Fatal(err)
		}
		places[table] = rows
	}
	for _, path := range []string{"/payment-methods", "/payments", "/payments/settings", "/audit", "/addon-installs/" + shopIID, "/addon-installs/" + shopIID + "/settings"} {
		places[path] = string(w.admin(http.MethodGet, path, nil))
	}
	pair := shopID + ":" + shopKey
	for what, text := range places {
		for _, form := range []string{shopKey, base64.StdEncoding.EncodeToString([]byte(shopKey)), hex.EncodeToString([]byte(shopKey)), base64.StdEncoding.EncodeToString([]byte(pair))} {
			if strings.Contains(text, form) {
				w.t.Errorf("%s: the key is there as %s", what, form)
			}
		}
	}
}

// payProvider is the provider's API, with a stranger's server beside it.
type payProvider struct {
	port     int
	roots    *x509.CertPool
	stranger atomic.Int32 // requests that came to the stranger's
	keyed    atomic.Int32 // requests that came with the key
	arrived  chan struct{}
	release  func() // lets /slow answer
	// failInvoice has the next invoice asked for fail, once.
	failInvoice atomic.Bool

	mu       sync.Mutex
	invoices map[string]providerInvoice
	returns  []providerRefund // it was asked for, a repeat of one too
}

// providerInvoice is an invoice as the provider has it, its amount in hundredths.
type providerInvoice struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// providerRefund is money the provider was asked to give back.
type providerRefund struct {
	Key      string `json:"key"`
	Invoice  string `json:"invoice"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

func newPayProvider(t *testing.T) *payProvider {
	t.Helper()
	open := make(chan struct{})
	p := &payProvider{roots: x509.NewCertPool(), arrived: make(chan struct{}, 1), release: sync.OnceFunc(func() { close(open) }), invoices: map[string]providerInvoice{}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if name, _, _ := strings.Cut(r.Host, ":"); name != providerHost {
			p.stranger.Add(1)
			return
		}
		if shop, key, _ := r.BasicAuth(); shop != shopID || key != shopKey {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		p.keyed.Add(1)
		if r.URL.Path == "/slow" {
			p.arrived <- struct{}{}
			<-open
		}
		p.serve(rw, r)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(p.release)
	p.roots.AddCert(server.Certificate())
	at, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if p.port, err = strconv.Atoi(at.Port()); err != nil {
		t.Fatal(err)
	}
	dnstest.Resolve(t, map[string]string{providerHost: "127.0.0.1", strangerHost: "127.0.0.1"})
	return p
}

// serve answers a request that came with the key, and says the key back, as an echo of a careless
// provider does.
func (p *payProvider) serve(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("X-Echo", r.Header.Get("Authorization"))
	if r.URL.Path == "/moved" {
		http.Redirect(rw, r, "https://"+strangerHost+":"+strconv.Itoa(p.port)+"/", http.StatusFound)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.URL.Path == "/refunds" {
		var back providerRefund
		if err := json.NewDecoder(r.Body).Decode(&back); err != nil {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		p.returns = append(p.returns, back)
		_ = json.NewEncoder(rw).Encode(back)
		return
	}
	in := p.invoices[strings.TrimPrefix(r.URL.Path, "/payments/")]
	if r.Method == http.MethodPost {
		if p.failInvoice.Swap(false) {
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		in.Status = "pending"
		p.invoices[in.ID] = in
	}
	_ = json.NewEncoder(rw).Encode(struct {
		providerInvoice
		Key string `json:"key"`
	}{in, shopKey})
}

func (p *payProvider) paid(ext string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	in := p.invoices[ext]
	in.Status = "paid"
	p.invoices[ext] = in
}

func (p *payProvider) invoice(ext string) providerInvoice {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.invoices[ext]
}

// refunds are those it was asked for so far.
func (p *payProvider) refunds() []providerRefund {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.returns)
}

func shopBootstrap() string {
	return v3auth.BootstrapPrefix + strings.Repeat("Q", v3auth.TokenChars-1) + "A"
}

// payAdapter is the adapter's process: it reaches the panel over the listener of the addons alone, and
// the provider through the panel.
type payAdapter struct {
	w     *payWorld
	token string
	// before, set before start, runs with an item in hand, before the adapter looks at it.
	before func(kind string)

	kill context.CancelFunc
	done sync.WaitGroup

	mu     sync.Mutex
	read   bytes.Buffer // every byte the panel gave it
	orders []payOrder   // the invoices it was asked for, those that failed too
}

// payOrder is what the adapter is told of an invoice to open.
type payOrder struct {
	Key          string `json:"idempotency_key"`
	ReturnURL    string `json:"return_url"`
	WebhookURL   string `json:"webhook_url"`
	ReceiptEmail string `json:"receipt_email"`
}

// newAdapter is an adapter with its session, which does not poll yet.
func (w *payWorld) newAdapter() *payAdapter {
	w.t.Helper()
	a := &payAdapter{w: w}
	status, body := a.send(context.Background(), "/session", v3auth.BootstrapScheme+shopBootstrap(), "", map[string]any{"sdk": "go", "addon_api": []string{"3.0"}})
	var session struct{ Token string }
	if err := json.Unmarshal(body, &session); status != http.StatusOK || err != nil {
		w.t.Fatalf("handshake: %d %s", status, body)
	}
	a.token = "Bearer " + session.Token
	return a
}

// start has the adapter poll until it is killed or the test ends. It may be started again after a kill.
func (a *payAdapter) start() *payAdapter {
	a.w.t.Helper()
	ctx, kill := context.WithCancel(context.Background())
	a.kill = kill
	a.done.Go(func() { a.poll(ctx) })
	a.w.t.Cleanup(func() { kill(); a.done.Wait() })
	a.w.until("the adapter's poll", a.live)
	return a
}

func (a *payAdapter) live() bool { return a.w.p.AddonInbox.Live(shopIID, shopLane) }

type payItem struct {
	ID, Lease, Kind string
	Body            struct {
		payOrder
		Amount struct {
			Minor    int64  `json:"minor"`
			Currency string `json:"currency"`
		} `json:"amount"`
		PaymentID     int64               `json:"payment_id"`
		ExternalID    string              `json:"external_id"`
		RemoteIP      string              `json:"remote_ip"`
		Headers       map[string][]string `json:"headers"`
		SecretHeaders map[string]string   `json:"secret_headers"`
		Body          []byte              `json:"body_base64"`
	}
}

func (a *payAdapter) poll(ctx context.Context) {
	for ctx.Err() == nil {
		status, body := a.call(ctx, "/inbox/poll", "", map[string]any{"lanes": []string{shopLane}, "max": 16, "wait_ms": 25000})
		var got struct{ Items []payItem }
		if status != http.StatusOK || json.Unmarshal(body, &got) != nil {
			return
		}
		for _, item := range got.Items {
			a.done.Go(func() {
				if a.before != nil {
					a.before(item.Kind)
				}
				// The answer goes out even from an adapter that polls no more; a caller that has gone
				// has no use for it.
				a.call(context.Background(), "/inbox/"+item.Lease, "", a.answer(item))
			})
		}
	}
}

// answer does what item asks for.
func (a *payAdapter) answer(item payItem) map[string]any {
	fail := func(code string, retry bool) map[string]any {
		return map[string]any{"ok": false, "error": map[string]any{"code": code, "retry": retry}}
	}
	ok := func(result map[string]any) map[string]any { return map[string]any{"ok": true, "result": result} }
	// ask is the provider's word on the invoice at path; answered: it took the key.
	ask := func(method, path, body string) (said providerInvoice, answered bool) {
		got, _ := a.fetch(method, providerHost, path, body, item.ID, true)
		answered = got.Status == http.StatusOK && json.Unmarshal([]byte(got.Body), &said) == nil
		return said, answered
	}
	switch item.Kind {
	case "payment.check":
		if _, taken := ask(http.MethodGet, "/me", ""); !taken {
			return ok(map[string]any{"ok": false, "problems": []any{map[string]any{"field": "secret_key", "code": "bad_credentials"}}})
		}
		return ok(map[string]any{"ok": true})
	case "payment.invoice":
		a.mu.Lock()
		a.orders = append(a.orders, item.Body.payOrder)
		a.mu.Unlock()
		order, err := json.Marshal(providerInvoice{ID: "yk-" + strconv.FormatInt(item.Body.PaymentID, 10), Amount: item.Body.Amount.Minor, Currency: item.Body.Amount.Currency})
		if err != nil {
			panic(err)
		}
		made, answered := ask(http.MethodPost, "/payments", string(order))
		if !answered {
			return fail("provider_unavailable", true)
		}
		return ok(map[string]any{"external_id": made.ID, "pay_url": checkoutPage + made.ID})
	case "payment.status":
		in, answered := ask(http.MethodGet, "/payments/"+item.Body.ExternalID, "")
		if !answered {
			return fail("provider_unavailable", true)
		}
		return ok(map[string]any{"status": in.Status, "amount": map[string]any{"minor": in.Amount, "currency": in.Currency, "exp": 2}})
	case "payment.refund":
		back, err := json.Marshal(providerRefund{Key: item.Body.Key, Invoice: item.Body.ExternalID, Amount: item.Body.Amount.Minor, Currency: item.Body.Amount.Currency})
		if err != nil {
			panic(err)
		}
		if _, answered := ask(http.MethodPost, "/refunds", string(back)); !answered {
			return fail("provider_unavailable", true)
		}
		return ok(map[string]any{})
	case "payment.webhook":
		if !a.genuine(item) {
			return fail("bad_request", false)
		}
		var notice struct{ ID string }
		_ = json.Unmarshal(item.Body.Body, &notice)
		return ok(map[string]any{"external_id": notice.ID})
	}
	return fail("bad_request", false)
}

// signatures are the algorithms of the signatures the adapter checks, by the header of each.
var signatures = map[string]string{"X-Sign-Md5": "md5-colon-secret", "X-Sign-Hashed": "hmac-sha256-sha256key", "X-Sign-Hmac": "hmac-sha256"}

// genuine: the notification of item is the provider's, by its signature, the key in a header or the
// address it came from.
func (a *payAdapter) genuine(item payItem) bool {
	for header, alg := range signatures {
		if mac := item.Body.Headers[header]; len(mac) == 1 {
			_, body := a.call(context.Background(), "/secrets/secret_key/verify", item.ID, map[string]any{"data": string(item.Body.Body), "alg": alg, "mac": mac[0]})
			var said struct{ Valid bool }
			return json.Unmarshal(body, &said) == nil && said.Valid
		}
	}
	return item.Body.SecretHeaders["X-Secret"] == "secret_key" || strings.HasPrefix(item.Body.RemoteIP, "185.71.76.")
}

// fetched is the host's answer, as the adapter has it.
type fetched struct {
	Status  int
	Headers map[string][]string
	Body    string
}

// fetch has the panel make a request, with the key or without it. refused is the panel's answer when it
// did not.
func (a *payAdapter) fetch(method, host, path, body, item string, key bool) (got fetched, refused string) {
	in := map[string]any{"method": method, "url": fmt.Sprintf("https://%s:%d%s", host, a.w.provider.port, path)}
	if body != "" {
		in["body"] = body
	}
	if key {
		in["secrets"] = []string{"secret_key"}
	}
	status, answer := a.call(context.Background(), "/net/fetch", item, in)
	if status != http.StatusOK || json.Unmarshal(answer, &got) != nil {
		return fetched{}, fmt.Sprintf("%d %s", status, answer)
	}
	return got, ""
}

// call is a request of the adapter's session. One past the rate is made again, as the SDK does.
func (a *payAdapter) call(ctx context.Context, path, item string, body any) (int, []byte) {
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		status, answer := a.send(ctx, path, a.token, item, body)
		if status != http.StatusTooManyRequests || time.Now().After(end) {
			return status, answer
		}
	}
}

func (a *payAdapter) send(ctx context.Context, path, authorization, item string, body any) (int, []byte) {
	raw, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://"+shopListener+"/api/v1/addon"+path, bytes.NewReader(raw))
	r.RemoteAddr = shopPeer + ":40000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", authorization)
	if item != "" {
		r.Header.Set("Mikan-Item", item)
	}
	got := httptest.NewRecorder()
	addonListener([]netip.AddrPort{netip.MustParseAddrPort(shopListener)}, a.w.p.addonsAPI, a.w.options.Log).ServeHTTP(got, r)
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = got.Header().Write(&a.read)
	a.read.Write(got.Body.Bytes())
	return got.Code, got.Body.Bytes()
}

// asked are the invoices the adapter was asked for so far, in their order.
func (a *payAdapter) asked() []payOrder {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.orders)
}

// seen is every byte the panel gave the adapter.
func (a *payAdapter) seen() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.read.String()
}
