//go:build load

package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgapi"
)

// The service bot_load_test.go loads: thousands of subscribers in the bot, a payment adapter of protocol
// v3 with open invoices, and an addon that follows the subscriptions.

// loadSubscribers is how many subscribers the test of the load has. The whole of it is for
// addons-load.yml; at hand a few hundred show the same in a minute:
//
//	go test -tags load -run '^TestBotLoad' ./internal/panel/app -args -load.subscribers=400
var loadSubscribers = flag.Int("load.subscribers", 5000, "the subscribers of the test of the load")

const (
	// loadTariff is the tariff of all the subscribers, the Standard one of world.json.
	loadTariff = 2
	// firstLoadChat is the Telegram account of the first subscriber; the others follow.
	firstLoadChat = 1_000_000
	// loadTill is the installation of the payment adapter.
	loadTill = "cardlink"
	// openAtTill is how many invoices of the adapter are open as the load begins.
	openAtTill = 200
	// tillTakes is how long the provider of the adapter takes over an answer.
	tillTakes = 200 * time.Millisecond
)

// paceOfBot are the limits of the official bot's outbox (cmd/mikan-telegram/run.go).
func paceOfBot() tgapi.Limits {
	limits := tgapi.DefaultLimits
	limits.Workers, limits.Apart = 16, true
	return limits
}

// loadWorld is a botWorld at the pace of Telegram, with the panel's clock going.
type loadWorld struct {
	*botWorld
	subscribers []loadSubscriber
	// late are those of them whose term is over, and nobody has told them yet.
	late []loadSubscriber
	// toBot counts what the panel answers the official bot.
	toBot *gauge
	bot   *runningBot
}

type loadSubscriber struct{ user, chat int64 }

// newLoadWorld is the world with n subscribers more, the term of every fifth just over, and the official
// bot running.
func newLoadWorld(t *testing.T, n int, with ...func(*botWorld)) *loadWorld {
	t.Helper()
	paced := func(w *botWorld) {
		w.botLimits, w.limited = paceOfBot(), true
		w.options = func(o *Options) { o.TelegramLimits = tgapi.DefaultLimits }
	}
	w := &loadWorld{botWorld: newBotWorld(t, "ru", officialBot, append(with, paced)...)}
	w.subscribe(n)
	t.Cleanup(w.runClock())
	w.toBot = newGauge(t, w.addons[officialBot].url)
	w.bot = w.startBot(&front{url: w.toBot.url})
	return w
}

// subscribe makes n subscribers who all wrote to the bot.
func (w *loadWorld) subscribe(n int) {
	w.t.Helper()
	var users, chats []int64
	for start := 1; start <= n; start += domain.MaxBatch {
		names, err := domain.BatchNames("load-{nnnnn}", int64(start), min(domain.MaxBatch, n-start+1))
		w.must(err)
		made, err := w.users.CreateMany(w.ctx, names, domain.ClientSpec{TariffID: loadTariff})
		w.must(err)
		for _, u := range made {
			users, chats = append(users, u.ID), append(chats, int64(firstLoadChat+len(chats)))
		}
	}
	now := w.clock().Unix()
	w.exec(`INSERT INTO tg_chats (tg_id, first_name, created_at, updated_at) SELECT chat, 'Load', $2, $2 FROM unnest($1::BIGINT[]) chat`, chats, now)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) SELECT x.*, $3 FROM unnest($1::BIGINT[], $2::BIGINT[]) x`, users, chats, now)
	var late []int64
	for i, user := range users {
		s := loadSubscriber{user: user, chat: chats[i]}
		w.subscribers = append(w.subscribers, s)
		if i%5 == 0 {
			w.late, late = append(w.late, s), append(late, user)
		}
	}
	w.exec(`UPDATE users SET expires_at = $2 WHERE id = ANY($1::BIGINT[])`, late, w.after("-1h"))
}

// restarts ends the bot and starts it anew, as the host does.
func (w *loadWorld) restarts() {
	w.bot.end()
	w.bot = w.startBot(&front{url: w.toBot.url})
}

// gauge stands between an addon and the panel and counts the answers it gets.
type gauge struct {
	url string
	// late is how long the answers to the messages of the addon are on their way (time.Duration).
	late atomic.Int64

	mu       sync.Mutex
	answered int
	refused  map[string]int // by the status and what was asked for: the 429 and the failures
}

func newGauge(t *testing.T, panel string) *gauge {
	t.Helper()
	to, err := url.Parse(panel)
	if err != nil {
		t.Fatal(err)
	}
	g := &gauge{refused: map[string]int{}}
	way := &http.Transport{MaxIdleConnsPerHost: botConns}
	srv := httptest.NewServer(&httputil.ReverseProxy{Transport: way, FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(to) },
		ModifyResponse: func(r *http.Response) error {
			g.count(r.StatusCode, operationAt(r.Request.URL.Path))
			if operationAt(r.Request.URL.Path) == "sendMessage" {
				time.Sleep(time.Duration(g.late.Load()))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// One that left asked for nothing more: a bot that stops ends its polls so.
			if !errors.Is(err, context.Canceled) {
				g.count(http.StatusBadGateway, operationAt(r.URL.Path))
			}
			w.WriteHeader(http.StatusBadGateway)
		}})
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		way.CloseIdleConnections()
	})
	g.url = srv.URL
	return g
}

func (g *gauge) count(status int, what string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answered++
	if status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		g.refused[fmt.Sprintf("%d %s", status, what)]++
	}
}

func (g *gauge) counts() (answered int, refused map[string]int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.answered, maps.Clone(g.refused)
}

// till is the payment adapter in its container, on the SDK. Its provider is of its own: it takes its time
// over an answer, and an invoice is open until paid.
type till struct {
	w     *loadWorld
	panel *gauge

	mu   sync.Mutex
	paid map[string]bool // by the external id
}

// withTill has the host run the adapter, which openTill installs.
func withTill(w *botWorld) {
	a := w.process(loadTill, 7)
	a.manifest = tillManifest(w.t)
	w.addons[loadTill] = a
}

// tillManifest is the manifest of an official adapter without its form and its secrets: nothing is to be
// filled in.
func tillManifest(t *testing.T) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(v3paytest.Manifest(t, loadTill), &m); err != nil {
		t.Fatal(err)
	}
	m["version"] = "3.0.1" // a version has one manifest, and 3.0.0 is there
	delete(m, "secrets")
	delete(m, "settings")
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// openTill installs the adapter, starts it and opens invoices of subscribers at it.
func (w *loadWorld) openTill(buyers []loadSubscriber) *till {
	w.t.Helper()
	a := w.addons[loadTill]
	v3paytest.Install(w.t, w.st, loadTill)
	sum := v3paytest.Store(w.t, w.st, a.manifest)
	w.exec(`UPDATE addon_installs SET version = '3.0.1', digest = $2, manifest_sha256 = $3 WHERE iid = $1`, loadTill, a.build(), sum)
	w.exec(`UPDATE addon_grants_v3 SET digest = $2, manifest_sha256 = $3 WHERE iid = $1`, loadTill, a.build(), sum)
	v3paytest.Save(w.t, w.st, loadTill, "{}", true)

	s := &till{w: w, panel: newGauge(w.t, a.url), paid: map[string]bool{}}
	app := addon.New(addon.WithManifest(a.manifest), addon.WithPanel(s.panel.url), addon.WithBootstrapFile(a.bootstrapFile))
	app.Handle("payment.invoice", s.invoice)
	app.Handle("payment.status", s.status)
	ctx, stop := context.WithCancel(w.ctx)
	ended := make(chan error, 1)
	go func() { ended <- app.Run(ctx) }()
	w.t.Cleanup(func() {
		stop()
		if err := <-ended; err != nil {
			w.t.Errorf("the adapter ended with %v", err)
		}
	})
	w.await("the adapter does not poll", func() bool { return w.p.AddonInbox.Live(loadTill, "payments") })

	users, chats := make([]int64, len(buyers)), make([]int64, len(buyers))
	for i, b := range buyers {
		users[i], chats[i] = b.user, b.chat
	}
	w.exec(`INSERT INTO payments (provider, payload, external_id, pay_url, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at, term_days)
		SELECT $3, 'load-' || x.id, 'seed-' || x.id, 'https://cardlink.link/pay/seed-' || x.id, x.chat, 'renew', x.id, $4, 'Standard', $5, 'RUB', 'pending', $6, 30
		FROM unnest($1::BIGINT[], $2::BIGINT[]) x (id, chat)`, users, chats, billing.AddonPrefix+loadTill, loadTariff, tillPrice, w.clock().Unix())
	return s
}

// tillPrice is what loadTariff costs for its term, in kopecks.
const tillPrice = 19900

func (s *till) invoice(_ *addon.Ctx, it *addon.Item) (any, error) {
	var in struct {
		PaymentID int64 `json:"payment_id"`
	}
	if err := json.Unmarshal(it.Body, &in); err != nil {
		return nil, err
	}
	time.Sleep(tillTakes)
	ext := fmt.Sprintf("load-%d", in.PaymentID)
	return map[string]any{"external_id": ext, "pay_url": "https://cardlink.link/pay/" + ext}, nil
}

func (s *till) status(_ *addon.Ctx, it *addon.Item) (any, error) {
	var in struct {
		ExternalID string `json:"external_id"`
	}
	if err := json.Unmarshal(it.Body, &in); err != nil {
		return nil, err
	}
	time.Sleep(tillTakes)
	s.mu.Lock()
	defer s.mu.Unlock()
	status := "pending"
	if s.paid[in.ExternalID] {
		status = "paid"
	}
	return map[string]any{"status": status, "amount": map[string]any{"minor": tillPrice, "currency": "RUB", "exp": 2}}, nil
}

// pay is a buyer paying the invoice at the address payURL.
func (s *till) pay(payURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paid[payURL[strings.LastIndex(payURL, "/")+1:]] = true
}

// follow gives the community addon the subscriptions of loadTariff to read, and tells it of their changes.
func (w *loadWorld) follow() {
	w.t.Helper()
	a := w.addons[communityBot]
	of, segment := addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSegment}}, v3auth.Segment{Tariffs: []int64{loadTariff}}
	w.must(w.st.Tx(w.ctx, func(q *db.Queries) error {
		_, err := w.p.AddonGrants.Approve(w.ctx, q, v3auth.Approval{IID: communityBot, Slot: v3auth.SlotCurrent, Grant: v3auth.GrantRecord{
			Digest: a.build(), ManifestSHA256: secure.SHA256Hex(string(a.manifest)), ConsentSHA256: strings.Repeat("e", 64), ContactsWindowDays: 30,
			Permissions: addonauth.Grant{"users:read": of, "events.users:read": of},
			Segments:    map[string]v3auth.Segment{"users:read": segment, "events.users:read": segment}, Events: []string{"user.updated"}}})
		return err
	}))
	a.session()
}

// await waits for ok.
func (w *loadWorld) await(what string, ok func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(botPatience); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Fatal(what)
		}
	}
}
