package tglink

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// ErrNotOwner: the subscription is not, or no longer, the account's it was to be taken from.
var ErrNotOwner = errors.New("not_owner")

// Status is how Link went.
type Status int

const (
	Done    Status = iota // linked to the account and shown there
	Already               // the account's already: shown there now
	Limit                 // the account holds model.MaxLinks already
	Taken                 // another account owns it and can be asked: Linked.Owner
)

// Linked is the subscription Link was about and what came of it.
type Linked struct {
	Status Status
	User   model.User
	Owner  int64
}

// Deps are what a Service asks. All are required.
type Deps struct {
	Store    *store.Store
	Settings *settings.Settings
	// Users wakes the addons told of a link.
	Users *domain.Users
	Now   func() time.Time
}

// Service links subscriptions. It is safe for concurrent use.
type Service struct{ d Deps }

// New makes a Service.
func New(d Deps) *Service { return &Service{d: d} }

// Link ties subscription userID to account tgID, by via (events.LinkedByCode, ...), and shows it
// there. An owner who cannot be asked, as they blocked the bot, is not in the way.
// domain.ErrNotFound: there is no such subscription.
func (s *Service) Link(ctx context.Context, tgID, userID int64, via string) (Linked, error) {
	row, err := s.d.Store.Q.GetUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return Linked{}, domain.ErrNotFound
	}
	if err != nil {
		return Linked{}, err
	}
	out := Linked{User: model.User(row)}
	// The check and the link are one transaction under the account's and the subscription's
	// locks: two links at once do not pass the limit together, nor take a subscription from
	// each other unseen.
	err = s.d.Store.TxRC(ctx, func(q *db.Queries) error {
		if out.Owner, err = lockedOwner(ctx, q, tgID, userID); err != nil {
			return err
		}
		var asking error
		linking := domain.LinkTg(ctx, q, tgID, userID, model.MaxLinks, s.d.Now(), func(prev int64) bool {
			var can bool
			can, asking = Reachable(ctx, q, prev)
			return can || asking != nil
		}, via)
		if asking != nil { // before linking, which takes it for an owner who can be asked
			return asking
		}
		if linking != nil {
			return linking
		}
		return q.SetTgCurrent(ctx, db.SetTgCurrentParams{Current: userID, TgID: tgID})
	})
	switch {
	case errors.Is(err, domain.ErrLinkLimit):
		out.Status = Limit
		return out, nil
	case errors.Is(err, domain.ErrLinkTaken):
		out.Status = Taken
		return out, nil
	case err != nil:
		return Linked{}, err
	case out.Owner == tgID:
		out.Status = Already
		return out, nil
	}
	s.d.Users.Told()
	return out, nil
}

// Owner is the account a subscription is linked to, 0 for none.
func (s *Service) Owner(ctx context.Context, userID int64) (int64, error) {
	return owner(ctx, s.d.Store.Q, userID)
}

// Transfer moves subscription userID from the account from, who said yes, to the account to and
// shows it there. ErrNotOwner: it became another's, or nobody's, meanwhile; domain.ErrLinkLimit:
// the account to holds model.MaxLinks already.
func (s *Service) Transfer(ctx context.Context, userID, from, to int64) error {
	err := s.d.Store.TxRC(ctx, func(q *db.Queries) error { return s.TransferTx(ctx, q, userID, from, to) })
	if err != nil {
		return err
	}
	s.d.Users.Told()
	return nil
}

// TransferTx is Transfer in the caller's READ COMMITTED transaction q; once it is committed the
// caller wakes the addons (domain.Users.Told).
func (s *Service) TransferTx(ctx context.Context, q *db.Queries, userID, from, to int64) error {
	now, err := lockedOwner(ctx, q, to, userID)
	if err != nil {
		return err
	}
	if now != from {
		return ErrNotOwner
	}
	if err := domain.LinkTg(ctx, q, to, userID, model.MaxLinks, s.d.Now(), nil, events.LinkedByTransfer); err != nil {
		return err
	}
	return q.SetTgCurrent(ctx, db.SetTgCurrentParams{Current: userID, TgID: to})
}

// Unlink takes subscription userID off the account from; the subscription stays. ErrNotOwner: it
// is not that account's.
func (s *Service) Unlink(ctx context.Context, userID, from int64) error {
	return s.d.Store.TxRC(ctx, func(q *db.Queries) error { return s.UnlinkTx(ctx, q, userID, from) })
}

// UnlinkTx is Unlink in the caller's transaction q.
func (s *Service) UnlinkTx(ctx context.Context, q *db.Queries, userID, from int64) error {
	n, err := q.UnlinkTgFrom(ctx, db.UnlinkTgFromParams{UserID: userID, TgID: from})
	if err != nil {
		return fmt.Errorf("tglink: unlink a subscription: %w", err)
	}
	if n == 0 {
		return ErrNotOwner
	}
	return nil
}

// lockedOwner is the owner of userID, whom nobody changes until the transaction q ends, as tgID is
// about to get it: the locks are domain.LinkTg's, in its order.
func lockedOwner(ctx context.Context, q *db.Queries, tgID, userID int64) (int64, error) {
	if err := q.LockTgLinks(ctx, tgID); err != nil {
		return 0, err
	}
	if _, err := q.LockUsers(ctx, []int64{userID}); err != nil {
		return 0, err
	}
	return owner(ctx, q, userID)
}

func owner(ctx context.Context, q *db.Queries, userID int64) (int64, error) {
	link, err := q.GetTgLink(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return link.TgID, err
}

// Reachable: the account has a chat with the bot and has not blocked it, so it can be asked.
func Reachable(ctx context.Context, q *db.Queries, tgID int64) (bool, error) {
	ch, err := q.GetTgChat(ctx, tgID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && ch.Blocked == 0, err
}
