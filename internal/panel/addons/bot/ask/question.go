package ask

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tglink"
	"mikan/internal/tgapi"
)

const (
	// answerTTL is how long a question waits for its answer.
	answerTTL = time.Hour
	// nonceChars is the length of what tells the buttons of a question from any others: 131 bits.
	nonceChars = 22
	// noteTimeout bounds what is written of a message once Telegram answered.
	noteTimeout = 15 * time.Second
)

// ErrMayNot: the installation that asks may not, as its grant was suspended or changed, or it was
// stopped, while its call was under way.
var ErrMayNot = errors.New("ask: the installation may not ask now")

// Bot is the panel's side of Telegram (tgate.Gateway).
type Bot interface {
	// Outbox and Client are nil while the bot is off.
	Outbox() *tgapi.Outbox
	Client() *tgapi.Client
	Lang(ctx context.Context) string
	Go(f func())
}

// Deps are what the Questions ask. All are required.
type Deps struct {
	Store *store.Store
	Links *tglink.Service
	// Billing is the shop whose balance the subscribers are asked about.
	Billing *billing.Service
	Bot     Bot
	// Told wakes the addons that read the feed of events (domain.Users.Told).
	Told func()
	Log  *slog.Logger
	Now  func() time.Time
}

// Words are a question: its Telegram HTML and its two buttons.
type Words struct{ Text, Yes, No string }

// Outcome is what came of an answer: the Telegram HTML the question's message becomes, and what is
// done once the transaction of the answer is committed, nil for nothing.
type Outcome struct {
	Text  string
	After func()
}

// Handler is what a kind of questions is about. Its methods change the database alone, in the
// transaction q, which may run again; w are the bot's words in its language.
type Handler interface {
	// Scope is what the grant of the installation that asked must hold for an answer to count.
	Scope() string
	Words(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Words, error)
	// Yes and No act on the answer. The question is gone in q already.
	Yes(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Outcome, error)
	No(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Outcome, error)
}

// Questions are the questions of the panel to the subscribers. They are safe for concurrent use.
type Questions struct {
	d        Deps
	handlers map[v3store.QuestionKind]Handler

	mu sync.Mutex
	// sending are the questions Telegram has yet to take, by the hash of their nonce.
	sending map[string]bool
	// balanceAsks are the questions about the balance of the last hour.
	balanceAsks hourly
}

// New makes the Questions, with the handlers of the transfers, the unlinks and the balance.
func New(d Deps) *Questions {
	s := &Questions{d: d, handlers: map[v3store.QuestionKind]Handler{}, sending: map[string]bool{}}
	s.Handle(v3store.QuestionTransfer, transfer{s})
	s.Handle(v3store.QuestionUnlink, unlink{s})
	s.Handle(v3store.QuestionBalance, balance{s})
	return s
}

// Handle has h answer for the questions of kind, before the first of them.
func (s *Questions) Handle(kind v3store.QuestionKind, h Handler) { s.handlers[kind] = h }

// Ask asks asked.Chat, by asked's Kind, IID, User, Chat, To and Request, and gives the question as it
// waits for its answer. One about the same is not asked again: the one that waits is given. It does not
// wait for Telegram: a question Telegram refuses is over.
//
// tgate.ErrOff: the bot is off. ErrMayNot: the installation may not ask. model.ErrNotFound: the bot
// cannot write to the account. model.ErrOwnerBusy: it is being asked about another account,
// model.ErrOwnerDeclined: it refused this one not long ago.
func (s *Questions) Ask(ctx context.Context, asked v3store.Question) (v3store.Question, error) {
	out, h := s.d.Bot.Outbox(), s.handlers[asked.Kind]
	if h == nil {
		return v3store.Question{}, fmt.Errorf("ask: no questions of the kind %q", asked.Kind)
	}
	if out == nil {
		return v3store.Question{}, tgate.ErrOff
	}
	nonce := secure.Token(nonceChars)
	asked.NonceSHA256 = secure.SHA256Hex(nonce)
	asked.CreatedAt = time.Unix(s.d.Now().Unix(), 0) // as it is read again
	asked.ExpiresAt = asked.CreatedAt.Add(answerTTL)
	table := bottext.Words(s.d.Bot.Lang(ctx))

	var open v3store.Question
	var words Words
	// From before anybody can read the question: one that is not being sent is taken for lost.
	s.setSending(asked.NonceSHA256, true)
	err := s.d.Store.TxRC(ctx, func(q *db.Queries) error {
		if err := mayAsk(ctx, q, asked, h.Scope()); err != nil {
			return err
		}
		var err error
		if open, err = s.open(ctx, q, asked); err != nil || open.NonceSHA256 != asked.NonceSHA256 {
			return err
		}
		// Refused, the question it was to take the place of stands: the transaction is taken back.
		if asked.Kind == v3store.QuestionBalance && !s.balanceAsks.take(asked.Chat, asked.NonceSHA256, asked.CreatedAt) {
			return billing.ErrTooMany
		}
		words, err = h.Words(ctx, q, open, table)
		return err
	})
	if err != nil || open.NonceSHA256 != asked.NonceSHA256 {
		s.setSending(asked.NonceSHA256, false)
		if err != nil {
			s.balanceAsks.giveBack(asked.Chat, asked.NonceSHA256)
			return v3store.Question{}, err
		}
		return open, nil
	}
	s.send(ctx, out, open, words, nonce)
	return open, nil
}

// mayAsk: the installation that asks may do so now, which it is held to until the transaction of q ends
// (a suspension that is under way ends no question it does not see), and the bot can write to the
// account asked.
func mayAsk(ctx context.Context, q *db.Queries, asked v3store.Question, scope string) error {
	if asked.IID != "" {
		may, err := v3store.LockAsker(ctx, q, asked.IID, scope)
		if err != nil {
			return err
		}
		if !may {
			return ErrMayNot
		}
	}
	can, err := tglink.Reachable(ctx, q, asked.Chat)
	if err != nil {
		return fmt.Errorf("ask: the chat of the account: %w", err)
	}
	if !can {
		return model.ErrNotFound
	}
	return nil
}

// open is asked once it is kept, or the question about the same that waits for its answer.
func (s *Questions) open(ctx context.Context, q *db.Queries, asked v3store.Question) (v3store.Question, error) {
	for {
		found, err := v3store.OpenQuestion(ctx, q, asked)
		switch {
		case errors.Is(err, v3auth.ErrNotFound):
			refused, err := q.IsAddonRefused(ctx, db.IsAddonRefusedParams{UserID: asked.User, TgID: asked.To, Now: asked.CreatedAt.Unix()})
			if err != nil {
				return v3store.Question{}, fmt.Errorf("ask: what the owner refused: %w", err)
			}
			if refused {
				return v3store.Question{}, model.ErrOwnerDeclined
			}
			id, added, err := v3store.AddQuestion(ctx, q, asked)
			if err != nil {
				return v3store.Question{}, err
			}
			if added {
				asked.ID = id
				return asked, nil
			}
			// Another was asked at this very moment: it is there now.
		case err != nil:
			return v3store.Question{}, err
		case s.over(found, asked):
			if _, err := v3store.TakeQuestion(ctx, q, found.ID); err != nil {
				return v3store.Question{}, err
			}
		case found.To != asked.To:
			return v3store.Question{}, model.ErrOwnerBusy
		default:
			return found, nil
		}
	}
}

// over: found waits for no answer any more, so asked takes its place: its time is up, the subscription
// has another owner since, the panel stopped before Telegram took it, or the subscriber has chosen
// another purchase.
func (s *Questions) over(found, asked v3store.Question) bool {
	return !asked.CreatedAt.Before(found.ExpiresAt) || found.Chat != asked.Chat || found.Message == 0 && !s.isSending(found.NonceSHA256) ||
		asked.Kind == v3store.QuestionBalance && !samePurchase(found, asked)
}

// send has Telegram take a question, unless it waits for no answer by the time its turn comes.
func (s *Questions) send(ctx context.Context, out *tgapi.Outbox, asked v3store.Question, words Words, nonce string) {
	kb := &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{
		{Text: words.Yes, CallbackData: pressOf(true, nonce)}, {Text: words.No, CallbackData: pressOf(false, nonce)},
	}}}
	var message int64
	out.Notice(asked.Chat, func(run context.Context, c *tgapi.Client) error {
		_, err := v3store.QuestionOfNonce(run, s.d.Store.Q, asked.NonceSHA256)
		if errors.Is(err, v3auth.ErrNotFound) || err == nil && !s.d.Now().Before(asked.ExpiresAt) {
			return nil
		}
		if err != nil {
			return err
		}
		sent, err := c.Send(run, asked.Chat, words.Text, kb, false)
		message = sent.MessageID
		return err
	}, func(err error) { s.sent(ctx, asked, message, err) })
}

// sent notes the message Telegram took a question as, 0 for one that was not sent. That one is over, and
// so is a question it refused, or that the bot stopped before: the outbox marks the chat of a subscriber
// who blocked the bot itself. Whoever asked may be gone by then, and ctx with him.
func (s *Questions) sent(ctx context.Context, asked v3store.Question, message int64, refused error) {
	defer s.setSending(asked.NonceSHA256, false)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noteTimeout)
	defer cancel()
	var err error
	if refused != nil || message == 0 {
		_, err = v3store.TakeQuestion(ctx, s.d.Store.Q, asked.ID)
	} else {
		err = s.d.Store.Q.SetAddonQuestionMessage(ctx, db.SetAddonQuestionMessageParams{MessageID: message, ID: asked.ID})
	}
	if err != nil {
		s.d.Log.Error("telegram: what came of a question to a subscriber is not saved", "kind", asked.Kind, "user", asked.User, "err", err)
	}
}

func (s *Questions) setSending(nonceSHA256 string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.sending[nonceSHA256] = true
	} else {
		delete(s.sending, nonceSHA256)
	}
}

func (s *Questions) isSending(nonceSHA256 string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sending[nonceSHA256]
}
