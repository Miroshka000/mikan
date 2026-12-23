package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// patience is how long the bot may take over a call; nothing waits for it to pass.
const patience = 10 * time.Second

const testAcc = "acc_TEST"

var anna = telegram.Person{ID: 555, FirstName: "Anna", Username: "anna"}

// panel is the addon API of a test: the fields are what it answers. A method no field is for is not
// there: the embedded API is nil.
type panel struct {
	API

	mu         sync.Mutex
	cfg        BotConfig
	service    Service
	account    api.Account
	offers     map[string][]api.Offer // by kind
	accountErr error
	calls      []string
}

func (p *panel) called(what string) func() {
	p.mu.Lock()
	p.calls = append(p.calls, what)
	return p.mu.Unlock
}

func (p *panel) Config(context.Context) (BotConfig, error) {
	defer p.called("config")()
	return p.cfg, nil
}

func (p *panel) Service(context.Context) (Service, error) {
	defer p.called("service")()
	return p.service, nil
}

func (p *panel) Account(_ context.Context, acc, expand string) (api.Account, error) {
	defer p.called("account " + expand)()
	if acc != testAcc {
		return api.Account{}, errors.New("another account")
	}
	return p.account, p.accountErr
}

func (p *panel) Offers(_ context.Context, _ string, q api.ListAccountOffersQuery) ([]api.Offer, error) {
	defer p.called("offers " + q.Kind)()
	return p.offers[q.Kind], nil
}

func (p *panel) Promocodes(context.Context, string) (bool, error) {
	defer p.called("promocodes")()
	return true, nil
}

func (p *panel) SetMenu(_ context.Context, _ string, message int64) error {
	defer p.called("menu")()
	p.account.MenuMessageID = &message
	return nil
}

func (p *panel) TagCampaign(_ context.Context, _, campaign string) error {
	defer p.called("campaign " + campaign)()
	return nil
}

// set changes what the panel answers.
func (p *panel) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change()
}

// made are the calls the bot has made so far.
func (p *panel) made() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// card is the addon's card.
type card struct {
	mu    sync.Mutex
	lines []string
}

func (c *card) add(line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines = append(c.lines, line)
}

func (c *card) Degraded(code string, message map[string]string) {
	if message["ru"] == "" || message["en"] == "" {
		code += " without a message"
	}
	c.add("degraded " + code)
}
func (c *card) Recovered(code string) { c.add("recovered " + code) }

func (c *card) is() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.lines, ", ")
}

// stage is the bot between a panel and a Telegram of the test.
type stage struct {
	t     *testing.T
	panel *panel
	tg    *telegram.Server
	card  *card
	bot   *Bot
	out   *tgapi.Outbox
	run   func() // starts the outbox
}

// newStage has Anna with one subscription. The outbox runs unless the test holds it.
func newStage(t *testing.T) *stage {
	t.Helper()
	s := heldStage(t)
	s.run()
	return s
}

// heldStage is a stage whose outbox sends nothing before run.
func heldStage(t *testing.T) *stage {
	t.Helper()
	w := bottext.Words("ru")
	name, user, support := "Anna", int64(1), "https://t.me/mikan_support"
	p := &panel{
		cfg:     testConfig("ru"),
		service: Service{Brand: "Mikan VPN", SupportURL: &support, SubscriptionsMax: 5},
		account: api.Account{Account: testAcc, Lang: "ru", Current: &user,
			Subscriptions: []api.AccountSubscription{{User: user, Name: &name, State: "active",
				Vars: map[string]string{"state": w.StateActive, "term": "до 4 февраля 2027 — осталось 20 дней", "traffic": "32 ГБ из 150 ГБ", "devices": "3 из 3"}}},
			Offers: []api.Offer{{Kind: offerNew, ID: "t_2_30"}}},
		offers: map[string][]api.Offer{},
	}
	s := &stage{t: t, panel: p, tg: telegram.New(telegram.Config{}), card: &card{}}
	srv := httptest.NewServer(s.tg)
	t.Cleanup(srv.Close)
	client := tgapi.NewClient(srv.URL, "1:test", nil)
	s.out = tgapi.NewOutbox(client, tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 2, MaxTries: 3}, time.Now, nil,
		func(err error) { t.Logf("not sent: %v", err) })
	var work sync.WaitGroup
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(func() {
		stop()
		work.Wait()
	})
	s.run = func() { work.Go(func() { s.out.Run(ctx) }) }
	s.bot = New(Deps{API: p, Client: client, Outbox: s.out, Status: s.card, Go: work.Go, Log: slog.New(slog.DiscardHandler), Now: time.Now})
	return s
}

// testConfig is the setup of a fresh bot as the panel tells it.
func testConfig(lang string) BotConfig {
	def := bottext.Default(lang)
	texts := bottext.DefaultTexts(lang)
	cfg := BotConfig{Lang: lang, MiniApp: true, PromoButton: true, CleanChat: true,
		Texts: Texts{Welcome: bottext.Template(texts.Welcome), Main: bottext.Template(texts.Main), Renew: bottext.Template(texts.Renew),
			Expiring: bottext.Template(texts.Expiring), Expired: bottext.Template(texts.Expired), Traffic90: bottext.Template(texts.Traffic90),
			TrafficEnd: bottext.Template(texts.TrafficEnd), Channel: bottext.Template(texts.Channel), FreeButton: texts.FreeButton}}
	for _, b := range def.Buttons {
		cfg.Menu = append(cfg.Menu, MenuButton{ID: b.ID, Action: b.Action, Text: b.Label, On: b.On, Row: b.Row, Icon: b.Icon, URL: b.URL})
	}
	return cfg
}

// update hands the bot what Anna did.
func (s *stage) update(sent telegram.Sent, link *bot.Link) {
	s.t.Helper()
	var up tgapi.Update
	if err := json.Unmarshal(sent.Raw, &up); err != nil {
		s.t.Fatal(err)
	}
	if err := s.bot.Update(context.Background(), up, testAcc, link); err != nil {
		s.t.Fatal(err)
	}
}

func (s *stage) say(text string) { s.t.Helper(); s.update(s.tg.Say(anna, text), nil) }

// press taps a button of the message, which need not have it.
func (s *stage) press(message int64, data string) {
	s.t.Helper()
	sent, err := s.tg.Push(tgapi.Update{CallbackQuery: &tgapi.CallbackQuery{ID: "q", From: tgapi.User{ID: anna.ID}, Data: data,
		Message: &tgapi.Message{MessageID: message, Chat: tgapi.Chat{ID: anna.ID, Type: "private"}}}})
	if err != nil {
		s.t.Fatal(err)
	}
	s.update(sent, nil)
}

// done are the calls of method after the first from calls, once there are n of them that went
// through, an edit to what the message has already among them.
func (s *stage) done(from int, method string, n int) []telegram.Call {
	s.t.Helper()
	refused := func(c telegram.Call) bool {
		return c.Refused != nil && !strings.Contains(c.Refused.Description, "message is not modified")
	}
	of := func(calls []telegram.Call) []telegram.Call {
		return slices.DeleteFunc(slices.Clone(calls), func(c telegram.Call) bool { return c.Method != method || refused(c) })
	}
	calls, ok := s.tg.Until(from, patience, func(calls []telegram.Call) bool { return len(of(calls)) >= n })
	if !ok {
		s.t.Fatalf("%d calls of %s are not made: %v", n, method, calls)
	}
	return of(calls)
}

// settle waits until the chat's turn has come again: what was asked for before is done.
func (s *stage) settle() {
	s.t.Helper()
	settled := make(chan struct{})
	s.out.Notice(anna.ID, func(context.Context, *tgapi.Client) error { return nil }, func(error) { close(settled) })
	select {
	case <-settled:
	case <-time.After(patience):
		s.t.Fatal("the outbox does not settle")
	}
}

// settingUp: the chats are being set up, and a change of the setup waits for the next update.
func (b *Bot) settingUp() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.setting
}

// menu has the bot send its menu and returns the message. The first update sets the chats up beside
// it: that is over too, and counts among the calls of no later update.
func (s *stage) menu() int64 {
	s.t.Helper()
	s.say("/start")
	s.settle()
	s.done(0, "setChatMenuButton", 1)
	s.panel.mu.Lock()
	defer s.panel.mu.Unlock()
	if s.panel.account.MenuMessageID == nil {
		s.t.Fatal("there is no menu")
	}
	return *s.panel.account.MenuMessageID
}

// buttons are the texts of a call's buttons with where they lead, a row a line.
func buttons(t *testing.T, c telegram.Call) string {
	t.Helper()
	raw, err := json.Marshal(c.Body["reply_markup"])
	if err != nil {
		t.Fatal(err)
	}
	var kb tgapi.Keyboard
	if err := json.Unmarshal(raw, &kb); err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, row := range kb.InlineKeyboard {
		var shown []string
		for _, b := range row {
			to := b.CallbackData + b.URL
			if b.WebApp != nil {
				to += b.WebApp.URL
			}
			shown = append(shown, b.Text+" > "+to)
		}
		rows = append(rows, strings.Join(shown, " | "))
	}
	return strings.Join(rows, "\n")
}

func refusal(code int, description string) telegram.Refusal {
	return telegram.Refusal{Code: code, Description: description}
}

var (
	linkDenied         = refusal(http.StatusForbidden, "link_host_denied: text: evil.dev is not on the list of the links this message may have")
	linkDeniedInButton = refusal(http.StatusForbidden, "link_host_denied: reply_markup.inline_keyboard[0][0].url: evil.dev is not on the list of the links this message may have")
)
