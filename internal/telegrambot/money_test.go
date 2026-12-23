package telegrambot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

// moneyPanel is a panel with a balance, its top-ups, the trial, the free plan and the channel.
type moneyPanel struct {
	*panel

	shop       api.Shop
	history    []api.BalanceEntry
	draft      *api.AccountTopup
	low, high  int64 // the bounds of a top-up, 0 for none
	photos     map[int64]bool
	member     *bool
	topupErr   error // of every step of a top-up
	trialErr   error
	freeErr    error
	invoiceErr error
	memberErr  error
	invoice    Invoice
}

// refusedBy is the panel's refusal of a subscriber.
func refusedBy(reason string) error {
	return &api.Error{Op: "test", Status: 409, Code: string(addonauth.CodeAccountRefused),
		Errors: []api.Detail{{Location: "reason", Value: reason}}}
}

func rub(minor int64) *api.Money { return &api.Money{Minor: minor, Currency: currencyRub, Exp: 2} }

// moneyStage is a stage with 750.50 RUB on the balance and top-ups of 100 to 5000.
func moneyStage(t *testing.T) (*stage, *moneyPanel) {
	t.Helper()
	s := newStage(t)
	m := &moneyPanel{panel: s.panel, low: 10000, high: 500000, photos: map[int64]bool{}}
	m.account.Balance = &api.AccountBalance{Enabled: true, Amount: rub(0), TopupMin: rub(m.low), TopupMax: rub(m.high)}
	s.bot.d.API = m
	return s, m
}

func (p *moneyPanel) Shop(context.Context) (api.Shop, error) {
	defer p.called("shop")()
	return p.shop, nil
}

func (p *moneyPanel) BalanceHistory(_ context.Context, _ string, limit int64) ([]api.BalanceEntry, error) {
	defer p.called(fmt.Sprintf("history %d", limit))()
	return p.history, nil
}

func (p *moneyPanel) TopupDraft(context.Context, string) (*api.AccountTopup, error) {
	defer p.called("draft")()
	if p.draft == nil {
		return nil, nil
	}
	draft := *p.draft
	return &draft, nil
}

func (p *moneyPanel) StartTopup(_ context.Context, _ string, amount *api.Money) (api.AccountTopup, error) {
	defer p.called("start")()
	if err := p.refuses(amount); err != nil {
		return api.AccountTopup{}, err
	}
	p.draft = &api.AccountTopup{Topup: 58, Status: "draft", Amount: amount, Details: "Card 0000 0000 0000 0000 <Example Bank>"}
	return *p.draft, nil
}

func (p *moneyPanel) SetTopupAmount(_ context.Context, _ string, topup int64, amount api.Money) (api.AccountTopup, error) {
	defer p.called(fmt.Sprintf("amount %d %d %s", topup, amount.Minor, amount.Currency))()
	if err := p.refuses(&amount); err != nil {
		return api.AccountTopup{}, err
	}
	p.draft.Amount = &amount
	return *p.draft, nil
}

func (p *moneyPanel) refuses(amount *api.Money) error {
	if amount != nil && (amount.Minor < p.low || amount.Minor > p.high) {
		return refusedBy("topup_amount")
	}
	return p.topupErr
}

func (p *moneyPanel) CancelTopup(_ context.Context, _ string, topup int64) error {
	defer p.called(fmt.Sprintf("cancel %d", topup))()
	p.draft = nil
	return p.topupErr
}

func (p *moneyPanel) SubmitTopup(_ context.Context, _ string, topup, message int64) (api.AccountTopup, error) {
	defer p.called(fmt.Sprintf("submit %d %d", topup, message))()
	if p.topupErr != nil {
		return api.AccountTopup{}, p.topupErr
	}
	p.draft = nil
	return api.AccountTopup{Topup: topup, Status: "pending"}, nil
}

func (p *moneyPanel) Trial(context.Context, string) (Given, error) {
	defer p.called("trial")()
	return Given{User: 14, Summary: "3 дн. · 5 ГБ · устройств: 1"}, p.trialErr
}

func (p *moneyPanel) FreePlan(context.Context, string) (Given, error) {
	defer p.called("free")()
	return Given{User: 14, Summary: "30 дн. · 10 ГБ · устройств: 1"}, p.freeErr
}

func (p *moneyPanel) Invoice(_ context.Context, _ string, r InvoiceRequest) (Invoice, error) {
	defer p.called(fmt.Sprintf("invoice %s %s %s", r.Kind, r.Offer, r.Method))()
	return p.invoice, p.invoiceErr
}

func (p *moneyPanel) Membership(_ context.Context, _ string, fresh bool) (api.Membership, error) {
	defer p.called(fmt.Sprintf("membership fresh=%v", fresh))()
	return api.Membership{Required: true, Member: p.member}, p.memberErr
}

// shown is the text and the buttons of the screen that act leads to: an edit of a message or a new one.
func (s *stage) shown(method string, act func()) (text, keyboard string) {
	s.t.Helper()
	s.settle()
	from := s.tg.Count()
	act()
	call := s.done(from, method, 1)[0]
	s.settle()
	return call.Str("text"), buttons(s.t, call)
}

// tapped is what a tap on data shows.
func (s *stage) tapped(menu int64, data string) (text, keyboard string) {
	s.t.Helper()
	return s.shown("editMessageText", func() { s.press(menu, data) })
}

// asBefore compares a screen with that of the bot of 2.x.
func asBefore(t *testing.T, file, step, text, keyboard string) {
	t.Helper()
	wantText, wantKeyboard := snapshot(t, file, step)
	if text != wantText {
		t.Errorf("%s: the text is\n%s\nwant\n%s", step, text, wantText)
	}
	if keyboard != wantKeyboard {
		t.Errorf("%s: the buttons are\n%s\nwant\n%s", step, keyboard, wantKeyboard)
	}
}

var errDown = errors.New("the panel restarts")

// asked tells whether the bot has made a call that begins with what since from.
func (p *panel) asked(from int, what string) bool {
	for _, c := range p.made()[from:] {
		if strings.HasPrefix(c, what) {
			return true
		}
	}
	return false
}

// picture is Anna sending a picture; as is a document when mime is set.
func (s *stage) picture(mime string) int64 {
	s.t.Helper()
	const message = 777
	m := &tgapi.Message{MessageID: message, From: &tgapi.User{ID: anna.ID}, Chat: tgapi.Chat{ID: anna.ID, Type: "private"}}
	if mime == "" {
		m.Photo = []tgapi.PhotoSize{{FileID: "photo"}}
	} else {
		m.Document = &tgapi.Document{FileID: "document", MimeType: mime}
	}
	if err := s.bot.Update(s.t.Context(), tgapi.Update{Message: m}, testAcc, nil); err != nil {
		s.t.Fatal(err)
	}
	return message
}
