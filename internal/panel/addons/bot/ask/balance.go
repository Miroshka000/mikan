package ask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"

	"mikan/internal/bottext"
	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgtext"
)

// ScopeInvoice is what an installation asks for a payment from the balance by.
const ScopeInvoice = "billing:invoice"

// balanceAsksPerHour is how many questions about its balance an account gets in an hour, of all the
// installations together: as many as it may open invoices.
const balanceAsksPerHour = 20

// balanceRequest is what a QuestionBalance keeps: the order and what the subscriber reads of it.
type balanceRequest struct {
	Order    billing.Order `json:"order"`
	Title    string        `json:"title"`
	Summary  string        `json:"summary"`
	Lang     string        `json:"lang"`
	Amount   int64         `json:"amount"`
	Currency string        `json:"currency"`
	// After is billing.Quoted's.
	After int64 `json:"after"`
}

func requestOf(asked v3store.Question) (balanceRequest, error) {
	var r balanceRequest
	if err := json.Unmarshal(asked.Request, &r); err != nil {
		return r, fmt.Errorf("ask: the order of a question: %w", err)
	}
	return r, nil
}

// samePurchase: a and b, questions of the balance, ask about the same at the same price, whatever was
// paid for between them.
func samePurchase(a, b v3store.Question) bool {
	first, err := requestOf(a)
	if err != nil {
		return false
	}
	second, err := requestOf(b)
	first.After, second.After = 0, 0
	return err == nil && first == second
}

// Balance asks the account tgID, for the installation iid, whether its balance may pay for o, and
// tells what that costs. An account is asked about one purchase at a time: another takes the place of
// the one that waits. Its errors are those of Ask, and the refusals of an invoice (billing.Refusal),
// billing.ErrTooMany past balanceAsksPerHour among them.
func (s *Questions) Balance(ctx context.Context, iid string, tgID int64, o billing.Order) (v3store.Question, billing.Quoted, error) {
	if s.d.Bot.Outbox() == nil {
		return v3store.Question{}, billing.Quoted{}, tgate.ErrOff
	}
	cost, err := s.d.Billing.Quote(ctx, s.d.Store.Q, tgID, o)
	if err != nil {
		return v3store.Question{}, billing.Quoted{}, err
	}
	has, err := s.d.Billing.BalanceOf(ctx, tgID)
	if err != nil {
		return v3store.Question{}, billing.Quoted{}, fmt.Errorf("ask: the balance of the account: %w", err)
	}
	if has < cost.Amount {
		return v3store.Question{}, billing.Quoted{}, billing.ErrBalanceLow
	}
	request, err := json.Marshal(balanceRequest{Order: o, Title: cost.Title, Summary: cost.Summary, Lang: cost.Lang, Amount: cost.Amount, Currency: cost.Currency, After: cost.After})
	if err != nil {
		return v3store.Question{}, billing.Quoted{}, fmt.Errorf("ask: the order of a question: %w", err)
	}
	asked, err := s.Ask(ctx, v3store.Question{Kind: v3store.QuestionBalance, IID: iid, User: o.UserID, Chat: tgID, Request: request})
	return asked, cost, err
}

// balance is the Handler of QuestionBalance: the yes takes the money, for what the question named at
// its price and for no other, and what it paid for comes after. The holder of the bot hears of it as of any payment
// (events.PaymentPaid); the rest is told in the question's place alone.
type balance struct{ s *Questions }

func (balance) Scope() string { return ScopeInvoice }

func (balance) Words(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Words, error) {
	r, err := requestOf(asked)
	if err != nil {
		return Words{}, err
	}
	text := fmt.Sprintf(w.BalanceAsk, html.EscapeString(w.Price(r.Amount, r.Currency)), tgtext.Unlinked(r.Title).HTML(), tgtext.Unlinked(r.Summary).HTML())
	if asked.User != 0 {
		name, err := nameOf(ctx, q, asked.User)
		if err != nil {
			return Words{}, err
		}
		text += "\n" + fmt.Sprintf(w.BalanceAskFor, name)
	}
	return Words{Text: text, Yes: w.BalanceYes, No: w.Cancel}, nil
}

func (b balance) Yes(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Outcome, error) {
	r, err := requestOf(asked)
	if err != nil {
		return Outcome{}, err
	}
	ctx = action.With(ctx, action.Call{Actor: action.Subscriber, AddonIID: asked.IID})
	p, err := b.s.d.Billing.PayFromBalance(ctx, q, asked.Chat, r.Order, billing.Quoted{Title: r.Title, Summary: r.Summary, Lang: r.Lang, Amount: r.Amount, Currency: r.Currency, After: r.After})
	if text := unpaid(err, w); text != "" {
		return Outcome{Text: text}, nil
	}
	if err != nil {
		return Outcome{}, fmt.Errorf("ask: pay from the balance: %w", err)
	}
	// The payment is of the installation that asked, as one it opens by itself is (action.Created).
	if err := v3store.NewObjectAccess(q).RecordOwn(ctx, q, asked.IID, []v3auth.ObjectKey{{Kind: v3auth.ResourcePayment, ID: strconv.FormatInt(p.ID, 10)}}); err != nil {
		return Outcome{}, err
	}
	return Outcome{Text: fmt.Sprintf(w.BalancePaid, html.EscapeString(w.Price(p.Amount, p.Currency))), After: func() {
		b.s.d.Log.Info("telegram: a subscriber let the balance pay for an addon's order", "payment", p.ID, "addon", asked.IID)
		if err := b.s.d.Billing.Apply(context.WithoutCancel(ctx), p.ID); err != nil {
			b.s.d.Log.Warn("telegram: what the balance paid for waits for the reconcile pass", "payment", p.ID, "err", err)
		}
	}}, nil
}

func (balance) No(_ context.Context, _ *db.Queries, _ v3store.Question, w *bottext.WordTable) (Outcome, error) {
	return Outcome{Text: w.BalanceKept}, nil
}

// unpaid is what the subscriber reads when the yes took nothing for err, "" for a failure of the
// panel's own.
func unpaid(err error, w *bottext.WordTable) string {
	switch {
	case errors.Is(err, billing.ErrPriceChanged):
		return w.BalancePriceChanged
	case errors.Is(err, billing.ErrBalanceLow):
		return w.BalanceShort
	case errors.Is(err, billing.ErrTooMany):
		return w.TooManyInvoices
	}
	if _, refused := model.Refusal(err); refused {
		return w.BalanceRefused
	}
	return ""
}
