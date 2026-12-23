package ask

import (
	"context"
	"errors"
	"fmt"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tglink"
)

// ScopeLink is what an installation asks for a transfer and an unlink by.
const ScopeLink = "accounts:link"

// refusedFor is how long after a no the same account does not ask for the subscription again.
const refusedFor = 24 * time.Hour

// Transfer asks the owner of subscription user, for the installation iid, whether the account to may
// have it. Its errors are those of Ask, and model.ErrLinkLimit: the account to has as many
// subscriptions as it may. A subscription that is not there, has no owner or is to's own is
// model.ErrNotFound like one whose owner the bot cannot write to.
func (s *Questions) Transfer(ctx context.Context, iid string, user, to int64) (v3store.Question, error) {
	if s.d.Bot.Outbox() == nil { // before the subscription: which one it is tells nothing then
		return v3store.Question{}, tgate.ErrOff
	}
	n, err := s.d.Store.Q.CountTgLinksOf(ctx, to)
	if err != nil {
		return v3store.Question{}, fmt.Errorf("ask: the subscriptions of the account: %w", err)
	}
	if n >= model.MaxLinks {
		return v3store.Question{}, model.ErrLinkLimit
	}
	owner, err := s.d.Links.Owner(ctx, user)
	if err != nil {
		return v3store.Question{}, fmt.Errorf("ask: the owner of the subscription: %w", err)
	}
	if owner == 0 || owner == to {
		return v3store.Question{}, model.ErrNotFound
	}
	return s.Ask(ctx, v3store.Question{Kind: v3store.QuestionTransfer, IID: iid, User: user, Chat: owner, To: to})
}

// Owners has the panel ask by itself, for an account that sent it a code or the address of the
// subscription (holder.LinkingDeps.Owners).
type Owners struct{ Questions *Questions }

var _ holder.Owners = Owners{}

// Ask implements holder.Owners.
func (o Owners) Ask(ctx context.Context, userID, owner, to int64) (holder.LinkResult, error) {
	_, err := o.Questions.Ask(ctx, v3store.Question{Kind: v3store.QuestionTransfer, User: userID, Chat: owner, To: to})
	switch {
	case errors.Is(err, model.ErrOwnerBusy):
		return holder.Busy, nil
	case errors.Is(err, model.ErrOwnerDeclined):
		return holder.Declined, nil
	case err != nil:
		return "", err
	}
	return holder.Asked, nil
}

// transfer is the Handler of QuestionTransfer.
type transfer struct{ s *Questions }

func (transfer) Scope() string { return ScopeLink }

func (transfer) Words(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Words, error) {
	name, err := nameOf(ctx, q, asked.User)
	if err != nil {
		return Words{}, err
	}
	to, err := accountOf(ctx, q, asked.To)
	if err != nil {
		return Words{}, err
	}
	return Words{Text: fmt.Sprintf(w.TransferAsk, name, to), Yes: w.TransferAllow, No: w.TransferDeny}, nil
}

func (t transfer) Yes(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Outcome, error) {
	err := t.s.d.Links.TransferTx(ctx, q, asked.User, asked.Chat, asked.To)
	switch {
	case errors.Is(err, tglink.ErrNotOwner):
		return stale(w), nil
	case errors.Is(err, domain.ErrLinkLimit):
		// The owner did not refuse, and no notice says this, so the panel does.
		came := stale(w)
		came.After = func() { t.s.write(asked.To, fmt.Sprintf(w.LinkLimit, model.MaxLinks)) }
		return came, nil
	case err != nil:
		return Outcome{}, err
	}
	name, err := nameOf(ctx, q, asked.User)
	if err != nil {
		return Outcome{}, err
	}
	told, err := t.s.tell(ctx, q, events.TransferConfirmed, asked.User, asked.To, events.Settled{}, fmt.Sprintf(w.TransferNotice, name))
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{Text: fmt.Sprintf(w.TransferDone, name), After: func() {
		t.s.d.Log.Info("telegram: the owner let a subscription go to another account", "user", asked.User, "addon", asked.IID)
		told()
	}}, nil
}

func (t transfer) No(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Outcome, error) {
	until := t.s.d.Now().Add(refusedFor).Unix()
	if err := q.AddAddonRefusal(ctx, db.AddAddonRefusalParams{UserID: asked.User, TgID: asked.To, Until: until}); err != nil {
		return Outcome{}, fmt.Errorf("ask: keep what the owner refused: %w", err)
	}
	name, err := nameOf(ctx, q, asked.User)
	if err != nil {
		return Outcome{}, err
	}
	told, err := t.s.tell(ctx, q, events.TransferDeclined, asked.User, asked.To, events.Settled{}, w.TransferDeniedNew)
	return Outcome{Text: fmt.Sprintf(w.TransferDenied, name), After: told}, err
}
