package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// stubAdapter is fakeAdapter with some answers put in its place, by path. It counts what it is
// asked.
type stubAdapter struct {
	*fakeAdapter
	turn    sync.Mutex
	answers map[string]http.HandlerFunc
	calls   map[string]int
}

func newStub(id string) *stubAdapter {
	return &stubAdapter{fakeAdapter: &fakeAdapter{id: id, status: map[string]addons.Status{}}, answers: map[string]http.HandlerFunc{}, calls: map[string]int{}}
}

func (a *stubAdapter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.turn.Lock()
	a.calls[r.URL.Path]++
	h := a.answers[r.URL.Path]
	a.turn.Unlock()
	if h != nil {
		h(w, r)
		return
	}
	a.fakeAdapter.ServeHTTP(w, r)
}

// answer puts h in the adapter's place at path; nil gives the path back to it.
func (a *stubAdapter) answer(path string, h http.HandlerFunc) {
	a.turn.Lock()
	defer a.turn.Unlock()
	a.answers[path] = h
}

// asked is how many times path was asked since the last call.
func (a *stubAdapter) asked(path string) int {
	a.turn.Lock()
	defer a.turn.Unlock()
	n := a.calls[path]
	a.calls[path] = 0
	return n
}

// reply answers with a status and a body, whatever is asked.
func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// hangUp closes the connection without an answer.
func hangUp(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

// elsewhere points at another address, which the panel does not follow.
func elsewhere(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Location", "https://evil.example/")
	w.WriteHeader(http.StatusFound)
}

// describes is a /v1/info answer for the adapter id with these capabilities and currencies.
func describes(id, name string, capabilities, currencies []string) http.HandlerFunc {
	caps, _ := json.Marshal(capabilities)
	cur, _ := json.Marshal(currencies)
	return reply(http.StatusOK, `{"id":"`+id+`","protocol":1,"version":"1.0.0","name":`+name+`,"currencies":`+string(cur)+`,"capabilities":`+string(caps)+`,
		"settings":[{"key":"shop_id","type":"string","required":true},{"key":"secret_key","type":"string","secret":true,"required":true}]}`)
}

// runStubs is the host running the adapters given, each by its id.
func runStubs(t *testing.T, dir string, stubs ...*stubAdapter) {
	t.Helper()
	st := addons.State{Adapters: map[string]addons.Installed{}}
	for _, a := range stubs {
		srv := httptest.NewServer(a)
		t.Cleanup(srv.Close)
		st.Adapters[a.id] = addons.Installed{Version: "1.0.0", Digest: "sha256:1", Status: "running", Listen: strings.TrimPrefix(srv.URL, "http://"), Token: "adapter-token"}
	}
	writeState(t, dir, st)
}

func stateFile(dir string) string { return filepath.Join(dir, "addons", "state.json") }

func writeState(t *testing.T, dir string, st addons.State) {
	t.Helper()
	raw, err := json.Marshal(st)
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(stateFile(dir)), 0o755))
	must(t, os.WriteFile(stateFile(dir), raw, 0o600))
}

// changeState is the host reporting something else of what it runs, until the returned undo.
func changeState(t *testing.T, dir string, change func(addons.State)) (undo func()) {
	t.Helper()
	was, err := os.ReadFile(stateFile(dir))
	must(t, err)
	var st addons.State
	must(t, json.Unmarshal(was, &st))
	change(st)
	writeState(t, dir, st)
	return func() { must(t, os.WriteFile(stateFile(dir), was, 0o600)) }
}

// stopAdapter is the host with the adapter id not running, until undo.
func stopAdapter(t *testing.T, dir, id string) (undo func()) {
	return changeState(t, dir, func(st addons.State) {
		a := st.Adapters[id]
		a.Status = "failed"
		st.Adapters[id] = a
	})
}

// breakSettings makes the settings of the adapter id unreadable, until undo.
func (e *env) breakSettings(id string) (undo func()) {
	e.t.Helper()
	ctx, set := context.Background(), settings.New(e.st.Q)
	was, _, err := settings.Get[AddonConfig](ctx, set, "addon."+id)
	must(e.t, err)
	must(e.t, e.st.Q.SetSetting(ctx, db.SetSettingParams{Key: "addon." + id, Value: "{"}))
	return func() { must(e.t, settings.Set(ctx, set, "addon."+id, was)) }
}

// noMarketplace is a panel without the marketplace, until undo.
func (e *env) noMarketplace() (undo func()) {
	was := e.s.d.Addons
	e.s.d.Addons = nil
	return func() { e.s.d.Addons = was }
}

// stubEnv is newEnv with the adapter "fake" running, switched on and answering as the test says.
func stubEnv(t *testing.T) (*env, *stubAdapter, string) {
	t.Helper()
	e, _, dir := adapterEnv(t, "fake")
	a := newStub("fake")
	runStubs(t, dir, a)
	e.switchOn("fake")
	return e, a, dir
}

func (e *env) switchOn(id string) {
	e.t.Helper()
	_, err := e.s.SetAddonConfig(context.Background(), id, true, addons.Settings{"shop_id": "12", "secret_key": adapterSecret})
	must(e.t, err)
}

// logged is what the log got since the last call, a line each, without the times.
func (e *env) logged() []string {
	var out []string
	for l := range strings.Lines(e.logs.String()) {
		_, rest, _ := strings.Cut(strings.TrimSuffix(l, "\n"), " ")
		out = append(out, rest)
	}
	e.logs.Reset()
	return out
}

// logValue is a value as the log's text handler writes it.
func logValue(s string) string {
	if strings.ContainsAny(s, " \"=") {
		return strconv.Quote(s)
	}
	return s
}

// lastPayment is the payment made last.
func (e *env) lastPayment() db.Payment {
	e.t.Helper()
	var id int64
	must(e.t, e.st.DB.QueryRowContext(context.Background(), "SELECT max(id) FROM payments").Scan(&id))
	return e.payment(id)
}

// An adapter that opens no invoice fails the payment. The admin gets a short code on it, the
// log the adapter's own words, and the buyer's side ErrProviderOff with the code, wrapped: the
// provider failed, it is not switched off.
func TestAdapterOpensNoInvoice(t *testing.T) {
	e, a, _ := stubEnv(t)
	const notJSON = "adapter /v1/invoices: invalid character 'o' in literal null (expecting 'u')"
	for i, c := range []struct {
		name   string
		answer http.HandlerFunc
		code   string
		log    string // the err of the log; a prefix of it, where the rest is the system's
	}{
		{"refused", reply(422, `{"code":"bad_credentials","message":"no such shop"}`), "bad_credentials", "adapter 422 bad_credentials: no such shop"},
		{"its provider is down", reply(502, `{"code":"provider_unavailable","message":"try later"}`), "provider_unavailable", "adapter 502 provider_unavailable: try later"},
		{"a failure without a code", reply(500, "oops"), "adapter_error", "adapter 500 adapter_error: "},
		{"another address", elsewhere, "adapter_error", "adapter 302 adapter_error: "},
		{"no id", reply(200, `{"pay_url":"https://pay.example/1"}`), "adapter_bad_invoice", "adapter 0 adapter_bad_invoice: no id or no https payment link"},
		{"a link without TLS", reply(200, `{"external_id":"x","pay_url":"http://pay.example/1"}`), "adapter_bad_invoice", "adapter 0 adapter_bad_invoice: no id or no https payment link"},
		{"not JSON", reply(200, "not json"), notJSON, notJSON},
		{"too long an answer", reply(200, strings.Repeat(" ", 1<<20+1)), "addon_bad_answer", "addon_bad_answer"},
		{"no answer", hangUp, "addon_unreachable", "addon_unreachable: Post "},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			a.answer("/v1/invoices", c.answer)
			e.logs.Reset()
			_, err := e.s.Invoice(ctx, InvoiceRequest{TgID: int64(1000 + i), TariffID: e.sale.ID, Provider: "addon:fake"})
			if !errors.Is(err, ErrProviderOff) || err.Error() != "provider_off: "+c.code {
				t.Fatalf("the buyer's side: %v", err)
			}
			if code, known := Refusal(err); known {
				t.Fatalf("told the buyer as the refusal %q", code)
			}
			p := e.lastPayment()
			if p.Status != PaymentFailed || p.Error != c.code || p.ExternalID.Valid || p.PayUrl != "" {
				t.Fatalf("the payment: %+v", p)
			}
			want := fmt.Sprintf(`level=WARN msg="billing: invoice" provider=addon:fake payment=%d err=`, p.ID) + strings.TrimSuffix(logValue(c.log), `"`)
			if got := e.logged(); len(got) != 1 || !strings.HasPrefix(got[0], want) {
				t.Fatalf("the log: %q, want %q", got, want)
			}
		})
	}
}

// A web order that fails to open keeps the same code, is tried again under the same key, and
// its receipt address and browser checkout go only to an adapter that takes them. The invoices
// of the bot carry neither.
func TestAdapterInvoiceRequests(t *testing.T) {
	e, _, dir := adapterEnv(t, "fake")
	ctx := context.Background()
	plain, receipts, browser := newStub("plain"), newStub("receipts"), newStub("browser")
	plain.answer("/v1/info", describes("plain", `{"en":"Plain"}`, []string{"webhook"}, []string{"RUB"}))
	receipts.answer("/v1/info", describes("receipts", `{"en":"Receipts"}`, []string{"receipt_email"}, []string{"RUB"}))
	browser.answer("/v1/info", describes("browser", `{"en":"Browser"}`, []string{"browser_checkout"}, []string{"RUB"}))
	runStubs(t, dir, plain, receipts, browser)
	cfg := e.s.Config(ctx)
	cfg.Website = true
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, cfg))
	e.s.d.CheckoutBase = func(context.Context) string { return "https://edge.example/sub/" }
	desc := e.sale.Name + " — " + model.Describe(model.Tariff(e.sale), 30, "en")
	hook := func(id string) string { return "https://panel.example:2053/sub/pay/addon/" + id + "/" + e.token }
	values := addons.Settings{"shop_id": "12", "secret_key": adapterSecret}
	must(t, settings.Set(ctx, e.s.d.Settings, settings.KeyDefaultLang, "en"))
	for i, c := range []struct {
		a       *stubAdapter
		email   string
		browser bool
	}{
		{plain, "", false},
		{receipts, "buyer@example.com", false},
		{browser, "", true},
	} {
		t.Run(c.a.id, func(t *testing.T) {
			ctx := t.Context()
			e.switchOn(c.a.id)
			order := WebOrder{Key: strings.Repeat(strconv.Itoa(i+1), 64), Email: "buyer@example.com", TariffID: e.sale.ID, Provider: "addon:" + c.a.id}
			c.a.answer("/v1/invoices", reply(502, `{"code":"provider_unavailable","message":"try later"}`))
			e.logs.Reset()
			_, err := e.s.WebInvoice(ctx, order)
			failed := e.lastPayment()
			if !errors.Is(err, ErrProviderOff) || err.Error() != "provider_off: provider_unavailable" || failed.Status != PaymentFailed || failed.Error != "provider_unavailable" {
				t.Fatalf("a web order the adapter failed: %v %+v", err, failed)
			}
			want := fmt.Sprintf(`level=WARN msg="billing: invoice" provider=addon:%s payment=%d err="adapter 502 provider_unavailable: try later"`, c.a.id, failed.ID)
			if got := e.logged(); !slices.Equal(got, []string{want}) {
				t.Fatalf("the log: %q, want %q", got, want)
			}
			c.a.answer("/v1/invoices", nil)
			p, err := e.s.WebInvoice(ctx, order)
			if err != nil || p.ID != failed.ID || p.Status != PaymentPending || p.PayUrl != "https://pay.example/"+p.ExternalID.String {
				t.Fatalf("tried again: %v %+v", err, p)
			}
			bot := e.invoice(555, 0, "addon:"+c.a.id)
			asked := []addons.InvoiceRequest{
				{Settings: values, PaymentID: p.ID, IdempotencyKey: "mikan-" + strconv.FormatInt(p.ID, 10), Amount: 19900, Currency: "RUB", Description: desc,
					ReturnURL: "https://edge.example/sub/shop?checkout=" + strings.TrimPrefix(p.Payload, "web_"), ReceiptEmail: c.email, BrowserCheckout: c.browser, WebhookURL: hook(c.a.id)},
				{Settings: values, PaymentID: bot.ID, IdempotencyKey: "mikan-" + strconv.FormatInt(bot.ID, 10), Amount: 19900, Currency: "RUB", Description: desc,
					ReturnURL: "https://t.me/mikan_test_bot", WebhookURL: hook(c.a.id)},
			}
			if !reflect.DeepEqual(c.a.invoices, asked) {
				t.Fatalf("asked for\n%+v\nwant\n%+v", c.a.invoices, asked)
			}
		})
	}
	// With the bot off a buyer returns to Telegram itself.
	e.s.SetTelegram(nil)
	e.invoice(556, 0, "addon:plain")
	if got := plain.invoices[len(plain.invoices)-1].ReturnURL; got != "https://t.me" {
		t.Fatalf("returns to %q with the bot off", got)
	}
}

// What the provider gets for its notification: 403 when the adapter refuses it (forged), 503
// when the panel could not make sure of it (the provider sends it again), 404 when there is no
// adapter to take it, as for a wrong address.
func TestAdapterWebhookAnswers(t *testing.T) {
	e, a, dir := stubEnv(t)
	p := e.invoice(555, 0, "addon:fake")
	note := []byte(`{"id":"` + p.ExternalID.String + `"}`)
	refused := func(code string) string {
		return `level=WARN msg="billing: adapter refused a webhook" addon=fake code=` + code + " ip=203.0.113.9"
	}
	differs := fmt.Sprintf(`level=ERROR msg="billing: adapter amount differs" payment=%d provider=addon:fake amount=1 currency=RUB`, p.ID)
	for _, c := range []struct {
		name            string
		webhook, status http.HandlerFunc // in the adapter's place
		break_          func() (undo func())
		want            int
		log             string
	}{
		{name: "taken", want: http.StatusOK},
		{name: "about nothing", webhook: reply(200, `{}`), want: http.StatusOK},
		{name: "refused", webhook: reply(400, `{"code":"bad_signature"}`), want: http.StatusForbidden, log: refused("bad_signature")},
		{name: "refused without a code", webhook: reply(401, ""), want: http.StatusForbidden, log: refused("adapter_error")},
		{name: "another address", webhook: elsewhere, want: http.StatusForbidden, log: refused("adapter_error")},
		{name: "failed", webhook: reply(500, `{"code":"internal"}`), want: http.StatusServiceUnavailable},
		{name: "not JSON", webhook: reply(200, "ok"), want: http.StatusServiceUnavailable},
		{name: "no answer", webhook: hangUp, want: http.StatusServiceUnavailable},
		{name: "the status is refused", status: reply(404, `{"code":"not_found"}`), want: http.StatusServiceUnavailable},
		{name: "the status failed", status: reply(502, `{"code":"provider_unavailable"}`), want: http.StatusServiceUnavailable},
		{name: "a smaller amount paid", status: reply(200, `{"status":"paid","amount":1,"currency":"RUB"}`), want: http.StatusOK, log: differs},
		{name: "the adapter is not running", break_: func() func() { return stopAdapter(t, dir, "fake") }, want: http.StatusNotFound},
		{name: "the settings are unreadable", break_: func() func() { return e.breakSettings("fake") }, want: http.StatusNotFound},
		{name: "no marketplace", break_: e.noMarketplace, want: http.StatusNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			a.answer("/v1/webhook", c.webhook)
			a.answer("/v1/status", c.status)
			if c.break_ != nil {
				defer c.break_()()
			}
			e.logs.Reset()
			if code := e.hook("addon/fake", e.token, "203.0.113.9", note, map[string]string{"X-Sig": "ok"}); code != c.want {
				t.Fatalf("answered %d, want %d", code, c.want)
			}
			var want []string
			if c.log != "" {
				want = []string{c.log}
			}
			if got := e.logged(); !slices.Equal(got, want) {
				t.Fatalf("the log: %q, want %q", got, want)
			}
			if got := e.payment(p.ID); got.Status != PaymentPending || got.Error != "" {
				t.Fatalf("the payment: %+v", got)
			}
		})
	}
}

// The adapter gets the provider's notification as it came, with the address it came from.
func TestAdapterWebhookIsHandedOver(t *testing.T) {
	e, a, _ := stubEnv(t)
	var got struct {
		Settings addons.Settings     `json:"settings"`
		RemoteIP string              `json:"remote_ip"`
		Headers  map[string][]string `json:"headers"`
		Body     []byte              `json:"body"`
	}
	a.answer("/v1/webhook", func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		reply(200, "{}")(w, r)
	})
	if code := e.hook("addon/fake", e.token, "203.0.113.9", []byte("a=1&b=\xff"), map[string]string{"X-Sig": "ok", "Content-Type": "text/plain"}); code != http.StatusOK {
		t.Fatalf("answered %d", code)
	}
	if got.RemoteIP != "203.0.113.9" || string(got.Body) != "a=1&b=\xff" || got.Settings["secret_key"] != adapterSecret ||
		!reflect.DeepEqual(got.Headers, map[string][]string{"X-Sig": {"ok"}, "Content-Type": {"text/plain"}}) {
		t.Fatalf("handed over: %+v", got)
	}
}

// The reconcile pass asks an adapter that does not answer once, not once per open invoice:
// each call may take its whole timeout. One that refuses an invoice is asked about the others,
// and another adapter's invoices are not held back.
func TestReconcileAsksASilentAdapterOnce(t *testing.T) {
	e, _, dir := adapterEnv(t, "fake")
	ctx := context.Background()
	a, other := newStub("fake"), newStub("other")
	runStubs(t, dir, a, other)
	e.switchOn("fake")
	e.switchOn("other")
	first, second, third := e.invoice(1, 0, "addon:fake"), e.invoice(2, 0, "addon:fake"), e.invoice(3, 0, "addon:other")
	const notJSON = "adapter /v1/status: invalid character 'o' in literal null (expecting 'u')"
	for _, c := range []struct {
		name   string
		answer http.HandlerFunc
		break_ func() (undo func())
		asked  int
		told   []db.Payment // the invoices the log tells of
		log    string       // the err of it; a prefix of it, where the rest is the system's
	}{
		{name: "pending", asked: 2},
		{name: "refused", answer: reply(404, `{"code":"not_found","message":"no such invoice"}`), asked: 2, told: []db.Payment{first, second}, log: "adapter 404 not_found: no such invoice"},
		{name: "its provider is down", answer: reply(502, `{"code":"provider_unavailable","message":"try later"}`), asked: 1, told: []db.Payment{first}, log: "adapter 502 provider_unavailable: try later"},
		{name: "not JSON", answer: reply(200, "not json"), asked: 1, told: []db.Payment{first}, log: notJSON},
		{name: "no answer", answer: hangUp, asked: 1, told: []db.Payment{first}, log: "addon_unreachable: Post "},
		{name: "not running", break_: func() func() { return stopAdapter(t, dir, "fake") }, told: []db.Payment{first}, log: "addon_not_installed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			a.answer("/v1/status", c.answer)
			if c.break_ != nil {
				defer c.break_()()
			}
			e.logs.Reset()
			e.s.Reconcile(ctx)
			if n := a.asked("/v1/status"); n != c.asked {
				t.Fatalf("asked %d times, want %d", n, c.asked)
			}
			if n := other.asked("/v1/status"); n != 1 {
				t.Fatalf("the other adapter asked %d times", n)
			}
			got := e.logged()
			if len(got) != len(c.told) {
				t.Fatalf("the log: %q", got)
			}
			for i, p := range c.told {
				want := fmt.Sprintf(`level=WARN msg="billing: invoice check" payment=%d provider=addon:fake err=`, p.ID) + strings.TrimSuffix(logValue(c.log), `"`)
				if !strings.HasPrefix(got[i], want) {
					t.Fatalf("the log: %q, want %q", got[i], want)
				}
			}
			for _, p := range []db.Payment{first, second, third} {
				if now := e.payment(p.ID); now.Status != PaymentPending || now.Error != "" {
					t.Fatalf("payment %d: %+v", p.ID, now)
				}
			}
		})
	}
	// Without the marketplace nothing is asked, and the log says so once per method.
	undo := e.noMarketplace()
	defer undo()
	e.logs.Reset()
	e.s.Reconcile(ctx)
	want := []string{
		fmt.Sprintf(`level=WARN msg="billing: invoice check" payment=%d provider=addon:fake err=addon_off`, first.ID),
		fmt.Sprintf(`level=WARN msg="billing: invoice check" payment=%d provider=addon:other err=addon_off`, third.ID),
	}
	if got := e.logged(); !slices.Equal(got, want) {
		t.Fatalf("without the marketplace: %q, want %q", got, want)
	}
}

// Buyers are offered the adapters that can take their rubles now, in one order, by the names
// the adapters have in their language; an adapter that says nothing of itself has its id.
func TestAdaptersOnOffer(t *testing.T) {
	e, _, dir := adapterEnv(t, "fake")
	ctx := context.Background()
	b, a, off, dollars, mute := newStub("b"), newStub("a"), newStub("off"), newStub("dollars"), newStub("mute")
	b.answer("/v1/info", describes("b", `{"ru":"Касса","en":"Cashier"}`, []string{"receipt_email"}, []string{"USD", "RUB"}))
	a.answer("/v1/info", describes("a", `{"de":"Kasse"}`, nil, []string{"RUB"}))
	dollars.answer("/v1/info", describes("dollars", `{"en":"Dollars"}`, nil, []string{"USD"}))
	mute.answer("/v1/info", reply(503, ""))
	runStubs(t, dir, b, a, off, dollars, mute)
	e.switchOn("a")
	e.switchOn("b")
	on := AddonConfig{Enabled: true, Values: addons.Settings{"shop_id": "12", "secret_key": adapterSecret}}
	half := AddonConfig{Enabled: true, Values: addons.Settings{"shop_id": "12"}}
	for _, id := range []string{"dollars", "mute"} {
		must(t, settings.Set(ctx, e.s.d.Settings, "addon."+id, on))
	}
	offered := func(want ...string) {
		t.Helper()
		if av := e.s.Available(ctx); !slices.Equal(av.Addons, want) {
			t.Fatalf("offered %v, want %v", av.Addons, want)
		}
	}
	offered("a", "b")
	var se *AddonSettingError
	if _, err := e.s.SetAddonConfig(ctx, "dollars", true, nil); !errors.As(err, &se) || se.Key != "currency" {
		t.Fatalf("switched on without rubles: %v", err)
	}
	must(t, settings.Set(ctx, e.s.d.Settings, "addon.a", half))
	offered("b")
	must(t, settings.Set(ctx, e.s.d.Settings, "addon.a", on))
	undo := e.breakSettings("a")
	offered("b")
	undo()
	undo = stopAdapter(t, dir, "a")
	offered("b")
	undo()
	undo = changeState(t, dir, func(st addons.State) {
		bot := st.Adapters["a"]
		bot.Kind, bot.Protocol = addons.KindBot, addons.Protocol2
		st.Adapters["a"] = bot
	})
	offered("b")
	undo()
	offered("a", "b")
	must(t, os.WriteFile(stateFile(dir), []byte("{"), 0o600))
	offered()
	undo = e.noMarketplace()
	offered()
	undo()
	runStubs(t, dir, b, a, off, dollars, mute)

	for _, c := range []struct {
		id, lang, name string
		receipt        bool
	}{
		{"b", "ru", "Касса", true}, {"b", "en", "Cashier", true}, {"b", "", "Касса", true},
		{"a", "en", "Kasse", false},
		{"mute", "en", "mute", false},
		{"ghost", "en", "ghost", false},
	} {
		if got, want := e.s.AddonCheckouts(ctx, []string{c.id}, c.lang), []AddonCheckout{{c.id, c.name, c.receipt}}; !slices.Equal(got, want) {
			t.Errorf("%s in %q: %+v", c.id, c.lang, got)
		}
		if name := e.s.AddonName(ctx, c.id, c.lang); name != c.name {
			t.Errorf("the name of %s in %q: %q", c.id, c.lang, name)
		}
	}
	defer e.noMarketplace()()
	if got := e.s.AddonCheckouts(ctx, []string{"b"}, "en"); !slices.Equal(got, []AddonCheckout{{ID: "b", Name: "b"}}) {
		t.Errorf("without the marketplace: %+v", got)
	}
}

// The API tells the admin's form apart by these errors: they come as the marketplace gave them.
func TestAddonSettingsWithoutTheAdapter(t *testing.T) {
	e, a, dir := stubEnv(t)
	ctx := context.Background()
	values := addons.Settings{"shop_id": "12", "secret_key": adapterSecret}
	undo := e.noMarketplace()
	if _, err := e.s.SetAddonConfig(ctx, "fake", true, values); !bare(err, addons.ErrUnavailable) {
		t.Fatalf("without the marketplace: %v", err)
	}
	undo()
	undo = stopAdapter(t, dir, "fake")
	if _, err := e.s.SetAddonConfig(ctx, "fake", true, values); !errors.Is(err, addons.ErrNotInstalled) {
		t.Fatalf("not running: %v", err)
	}
	undo()
	var ae *addons.Error
	a.answer("/v1/check", reply(502, `{"code":"provider_unavailable"}`))
	if _, err := e.s.SetAddonConfig(ctx, "fake", true, values); !errors.As(err, &ae) || ae.Status != 502 || ae.Code != "provider_unavailable" {
		t.Fatalf("the provider is down: %v", err)
	}
	a.answer("/v1/check", hangUp)
	if _, err := e.s.SetAddonConfig(ctx, "fake", true, values); !errors.Is(err, addons.ErrUnreachable) {
		t.Fatalf("no answer: %v", err)
	}
	undo = e.breakSettings("fake")
	if _, err := e.s.SetAddonConfig(ctx, "fake", true, values); err == nil || !strings.HasPrefix(err.Error(), "setting addon.fake: ") {
		t.Fatalf("settings unreadable: %v", err)
	}
	undo()
	if c, err := e.s.AddonConfig(ctx, "fake"); err != nil || !c.Enabled || c.Values["secret_key"] != adapterSecret {
		t.Fatalf("the settings kept: %+v %v", c, err)
	}
}

// A failure of the marketplace as billing reads it: the code the payment keeps, and whether the
// adapter refused or may be asked again. What failed stays in it as it was, in the log's text too.
func TestAdapterFailureV1(t *testing.T) {
	for _, c := range []struct {
		err     error
		code    string
		refused bool
	}{
		{&addons.Error{Status: 422, Code: "bad_credentials", Message: "no such shop"}, "bad_credentials", true},
		{&addons.Error{Status: 499, Code: "closed"}, "closed", true},
		{&addons.Error{Status: 500, Code: "adapter_error"}, "adapter_error", false},
		{&addons.Error{Code: "adapter_bad_invoice"}, "adapter_bad_invoice", true},
		{fmt.Errorf("%w: EOF", addons.ErrUnreachable), "addon_unreachable", false},
		{addons.ErrNotInstalled, "addon_unreachable", false},
		{addons.ErrBadAnswer, "addon_bad_answer", false},
		{context.DeadlineExceeded, "timeout", false},
	} {
		err := fmt.Errorf("refund: %w", failureV1(c.err))
		if !errors.Is(err, c.err) || err.Error() != "refund: "+c.err.Error() {
			t.Errorf("%v: told as %v", c.err, err)
		}
		if code := errCode(failureV1(c.err)); code != c.code {
			t.Errorf("%v: code %q, want %q", c.err, code, c.code)
		}
		if _, refused := adapterRefusal(err); refused != c.refused {
			t.Errorf("%v: refused %v", c.err, refused)
		}
	}
	if err := failureV1(nil); err != nil {
		t.Errorf("no failure: %v", err)
	}
	if e, refused := adapterRefusal(nil); refused || e != nil {
		t.Errorf("no failure is the refusal %v", e)
	}
}
