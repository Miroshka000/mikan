package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Tokens is v3auth.TokenStore over addon_tokens and addon_interactions.
type Tokens struct {
	st *store.Store
}

var _ v3auth.TokenStore = (*Tokens)(nil)

// NewTokens keeps the session tokens in st.
func NewTokens(st *store.Store) *Tokens {
	return &Tokens{st: st}
}

// IssueAccess stores rec and pushes out the oldest tokens of (rec.IID, rec.Epoch) past keep,
// in one serializable transaction after within: two sessions created at once cannot leave
// three live, and the handshake's own writes (Grants.Exchange) commit with the token or not
// at all.
func (s *Tokens) IssueAccess(ctx context.Context, rec v3auth.AccessRecord, keep int, within func(q *db.Queries) error) error {
	if keep < 1 || keep > math.MaxInt32 {
		return fmt.Errorf("v3store: keep %d tokens: out of range", keep)
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := within(q); err != nil {
			return err
		}
		if err := q.InsertAddonToken(ctx, db.InsertAddonTokenParams{
			Hash: rec.Hash, Iid: rec.IID, Epoch: rec.Epoch, Digest: rec.Digest, Addr: rec.Addr.String(),
			CreatedAt: rec.CreatedAt.Unix(), ExpiresAt: rec.ExpiresAt.Unix(),
		}); err != nil {
			return err
		}
		return q.TrimAddonTokens(ctx, db.TrimAddonTokensParams{Iid: rec.IID, Epoch: rec.Epoch, Keep: int32(keep)})
	})
	if err != nil {
		return fmt.Errorf("v3store: issue a token of %q: %w", rec.IID, err)
	}
	return nil
}

func (s *Tokens) AccessByHash(ctx context.Context, hash string) (v3auth.AccessRecord, error) {
	row, err := s.st.Q.GetAddonToken(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return v3auth.AccessRecord{}, v3auth.ErrNotFound
	}
	if err != nil {
		return v3auth.AccessRecord{}, fmt.Errorf("v3store: token: %w", err)
	}
	addr, err := netip.ParseAddr(row.Addr)
	if err != nil {
		return v3auth.AccessRecord{}, fmt.Errorf("v3store: token of %q: address: %w", row.Iid, err)
	}
	return v3auth.AccessRecord{
		Hash: row.Hash, IID: row.Iid, Epoch: row.Epoch, Digest: row.Digest, Addr: addr,
		CreatedAt: time.Unix(row.CreatedAt, 0), ExpiresAt: time.Unix(row.ExpiresAt, 0),
	}, nil
}

// dropInstallTokens drops the installation's tokens and interactions in the caller's
// transaction q, the one that changes its grant or state: a suspension, a stop or a removal
// leaves neither a session nor an interaction to act by, and commits with them gone or not at
// all. It gives the numbers dropped: the tokens go to the audit line, and both tell a
// suspension that ended something from a repeat that found nothing.
func dropInstallTokens(ctx context.Context, q *db.Queries, iid string) (tokens, interactions int64, err error) {
	tokens, err = q.DeleteAddonTokens(ctx, iid)
	if err != nil {
		return 0, 0, fmt.Errorf("v3store: drop the tokens of %q: %w", iid, err)
	}
	interactions, err = q.DeleteAddonInteractions(ctx, iid)
	if err != nil {
		return 0, 0, fmt.Errorf("v3store: drop the interactions of %q: %w", iid, err)
	}
	return tokens, interactions, nil
}

// Interactions is v3auth.InteractionStore over addon_interactions.
type Interactions struct {
	q *db.Queries
}

var _ v3auth.InteractionStore = (*Interactions)(nil)

// NewInteractions reads the interactions through q.
func NewInteractions(q *db.Queries) *Interactions {
	return &Interactions{q: q}
}

// InteractionByHash answers an expired interaction too: the service tells
// interaction_expired from an unknown one.
func (s *Interactions) InteractionByHash(ctx context.Context, iid, hash string) (v3auth.Interaction, error) {
	row, err := s.q.GetAddonInteraction(ctx, db.GetAddonInteractionParams{Iid: iid, Hash: hash})
	if errors.Is(err, sql.ErrNoRows) {
		return v3auth.Interaction{}, v3auth.ErrNotFound
	}
	if err != nil {
		return v3auth.Interaction{}, fmt.Errorf("v3store: interaction of %q: %w", iid, err)
	}
	return v3auth.Interaction{
		Hash: row.Hash, IID: row.Iid, Account: row.Account, TgID: row.TgID,
		Source: v3auth.InteractionSource(row.Source), ExpiresAt: time.Unix(row.ExpiresAt, 0),
	}, nil
}
