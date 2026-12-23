package ask

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgapi"
)

// The data of a question's buttons: pressPrefix, one of the two answers, ":" and the nonce.
const (
	pressPrefix = holder.PanelPrefix + "0:"
	pressYes    = "y"
	pressNo     = "n"
)

var _ holder.Presses = (*Questions)(nil)

// pressOf is the data of a button of the question with nonce.
func pressOf(yes bool, nonce string) string {
	if yes {
		return pressPrefix + pressYes + ":" + nonce
	}
	return pressPrefix + pressNo + ":" + nonce
}

// readPress reads the data of a button; ok: it is one of a question.
func readPress(data string) (yes bool, nonce string, ok bool) {
	rest, ours := strings.CutPrefix(data, pressPrefix)
	answer, nonce, whole := strings.Cut(rest, ":")
	return answer == pressYes, nonce, ours && whole && (answer == pressYes || answer == pressNo)
}

// Press implements holder.Presses: it acts on the answer to a question. An error: nothing was done, and
// the press is to come again.
func (s *Questions) Press(ctx context.Context, press *tgapi.CallbackQuery) error {
	if press.Message == nil {
		return nil
	}
	w := bottext.Words(s.d.Bot.Lang(ctx))
	yes, asked, err := s.pressed(ctx, press)
	if errors.Is(err, v3auth.ErrNotFound) {
		// Answered already or taken back. The message stays: it may tell of the answer.
		s.answer(ctx, press.ID, w.TransferStale)
		return nil
	}
	if err != nil {
		return err
	}
	var came Outcome
	if err := s.d.Store.TxRC(ctx, func(q *db.Queries) error {
		var err error
		came, err = s.decide(ctx, q, asked, yes, w)
		return err
	}); err != nil {
		return fmt.Errorf("ask: the answer to a question of the kind %s: %w", asked.Kind, err)
	}
	s.answer(ctx, press.ID, "")
	s.edit(press.Message.Chat.ID, press.Message.MessageID, came.Text)
	if came.After != nil {
		came.After()
	}
	return nil
}

// pressed is the question whose button was pressed in its own chat under its own message;
// v3auth.ErrNotFound: there is no such question.
func (s *Questions) pressed(ctx context.Context, press *tgapi.CallbackQuery) (yes bool, asked v3store.Question, err error) {
	yes, nonce, ok := readPress(press.Data)
	if !ok {
		return false, asked, v3auth.ErrNotFound
	}
	if asked, err = v3store.QuestionOfNonce(ctx, s.d.Store.Q, secure.SHA256Hex(nonce)); err != nil {
		return false, asked, err
	}
	// The press may come before the number of the message is saved: the nonce is in that one alone.
	if asked.Chat != press.Message.Chat.ID || asked.Message != 0 && asked.Message != press.Message.MessageID {
		return false, asked, v3auth.ErrNotFound
	}
	return yes, asked, nil
}

// decide deletes the question and does what the answer says, unless it counts no more: its time is up,
// or the installation that asked may not ask now.
func (s *Questions) decide(ctx context.Context, q *db.Queries, asked v3store.Question, yes bool, w *bottext.WordTable) (Outcome, error) {
	h, counts := s.handlers[asked.Kind], s.d.Now().Before(asked.ExpiresAt)
	// The installation before the question, in the order of a suspension.
	if h != nil && counts && asked.IID != "" {
		var err error
		if counts, err = v3store.LockAsker(ctx, q, asked.IID, h.Scope()); err != nil {
			return Outcome{}, err
		}
	}
	taken, err := v3store.TakeQuestion(ctx, q, asked.ID)
	switch {
	case err != nil:
		return Outcome{}, err
	case h == nil, !counts, !taken:
		return stale(w), nil
	case yes:
		return h.Yes(ctx, q, asked, w)
	}
	return h.No(ctx, q, asked, w)
}

// stale is the outcome of an answer that changes nothing.
func stale(w *bottext.WordTable) Outcome { return Outcome{Text: w.TransferStale} }

// answer stops the spinner of a pressed button; text, when set, pops up. Whether it did changes nothing.
func (s *Questions) answer(ctx context.Context, press, text string) {
	if c := s.d.Bot.Client(); c != nil {
		s.d.Bot.Go(func() { _ = c.Answer(ctx, press, text) })
	}
}

// edit puts text in the place of a question, without its buttons.
func (s *Questions) edit(chat, message int64, text string) {
	if out := s.d.Bot.Outbox(); out != nil {
		out.Reply(chat, "ask:"+strconv.FormatInt(chat, 10)+":"+strconv.FormatInt(message, 10), 1, func(ctx context.Context, c *tgapi.Client) error {
			return c.Edit(ctx, chat, message, text, nil)
		})
	}
}
