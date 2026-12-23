package ask

import (
	"context"
	"errors"
	"fmt"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tglink"
)

// Unlink asks the account owner, for the installation iid, whether subscription user is to be taken
// off it. Its errors are those of Ask; a subscription that is not the account's is model.ErrNotFound.
func (s *Questions) Unlink(ctx context.Context, iid string, user, owner int64) (v3store.Question, error) {
	if s.d.Bot.Outbox() == nil { // as in Transfer
		return v3store.Question{}, tgate.ErrOff
	}
	now, err := s.d.Links.Owner(ctx, user)
	if err != nil {
		return v3store.Question{}, fmt.Errorf("ask: the owner of the subscription: %w", err)
	}
	if now != owner {
		return v3store.Question{}, model.ErrNotFound
	}
	return s.Ask(ctx, v3store.Question{Kind: v3store.QuestionUnlink, IID: iid, User: user, Chat: owner})
}

// unlink is the Handler of QuestionUnlink. Who is asked is who hears what came of it, in the
// question's place, so the panel writes nothing more. A no holds nobody back: it was the owner's own
// subscription.
type unlink struct{ s *Questions }

func (unlink) Scope() string { return ScopeLink }

func (unlink) Words(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Words, error) {
	name, err := nameOf(ctx, q, asked.User)
	return Words{Text: fmt.Sprintf(w.ConfirmRemove, name), Yes: w.YesRemove, No: w.Cancel}, err
}

func (u unlink) Yes(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Outcome, error) {
	err := u.s.d.Links.UnlinkTx(ctx, q, asked.User, asked.Chat)
	if errors.Is(err, tglink.ErrNotOwner) {
		return stale(w), nil
	}
	if err != nil {
		return Outcome{}, err
	}
	came, err := u.came(ctx, q, asked, events.TransferConfirmed, w.Removed)
	if err != nil {
		return Outcome{}, err
	}
	told := came.After
	came.After = func() {
		u.s.d.Log.Info("telegram: a subscription removed from its account", "user", asked.User, "addon", asked.IID)
		told()
	}
	return came, nil
}

func (u unlink) No(ctx context.Context, q *db.Queries, asked v3store.Question, w *bottext.WordTable) (Outcome, error) {
	return u.came(ctx, q, asked, events.TransferDeclined, w.RemoveKept)
}

// came is the outcome text, with the name of the subscription in it, told as an event of typ.
func (u unlink) came(ctx context.Context, q *db.Queries, asked v3store.Question, typ, text string) (Outcome, error) {
	name, err := nameOf(ctx, q, asked.User)
	if err != nil {
		return Outcome{}, err
	}
	told, err := u.s.tell(ctx, q, typ, asked.User, asked.Chat, events.Settled{Unlink: true}, "")
	return Outcome{Text: fmt.Sprintf(text, name), After: told}, err
}
