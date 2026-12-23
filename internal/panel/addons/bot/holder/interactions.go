package holder

import (
	"context"
	"maps"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

const (
	// updateTTL is how long the interaction of an update opens the account (§4.7).
	updateTTL = 30 * time.Minute
	// repeatFor bounds what comes again: past it from the first time nothing given again prolongs
	// its interaction, so a holder that never confirms an update does not keep the account open.
	repeatFor = 2 * time.Hour
)

// Seed is what an interaction is made of: an update or an event by its id, once in a call, and the
// account. First is when the installation got it first; zero: it gets it now.
type Seed struct {
	ID    string
	TgID  int64
	First time.Time
	// Press is the id of the press an update is, "" of any other.
	Press string
}

// Issued is an interaction given: the account's handle acc_… and the itx_.
type Issued = v3store.Opened

// Issue gives iid the interactions of seeds, in their order, for ttl in the transaction q, which
// holds the installation's row (v3store.BotUpdates.HandOut): then a suspension takes them back. What
// is given again gets the same interaction. A new update prolongs the account's other live ones, as
// the subscriber has just acted; a notice does not. Each gives its calls too (Credits), whatever
// becomes of q: what is rolled back is given again as the same.
func (h *Holder) Issue(ctx context.Context, q *db.Queries, iid string, src v3auth.InteractionSource, seeds []Seed, ttl time.Duration) ([]Issued, error) {
	now := h.d.Now()
	until := now.Add(ttl)
	writing := map[int64]struct{}{}
	for _, s := range seeds {
		if src == v3auth.InteractionBot && s.First.IsZero() {
			writing[s.TgID] = struct{}{}
		}
	}
	openings := make([]v3store.Opening, len(seeds))
	for i, s := range seeds {
		end := until
		if !s.First.IsZero() {
			last := s.First.Add(repeatFor)
			if _, writes := writing[s.TgID]; last.Before(end) && (!writes || !last.After(now)) {
				end = last
			}
		}
		openings[i] = v3store.Opening{ID: s.ID, TgID: s.TgID, ExpiresAt: end}
	}
	issued, err := v3store.OpenInteractions(ctx, q, iid, src, openings, slices.Collect(maps.Keys(writing)), until, now)
	if err != nil {
		return nil, err
	}
	for i, s := range seeds {
		h.credits.give(iid, issued[i].Interaction, src, s, openings[i].ExpiresAt)
	}
	return issued, nil
}

// Notify gives iid the calls of the notices seeds that open no account, for ttl.
func (h *Holder) Notify(iid string, seeds []Seed, ttl time.Duration) {
	for _, s := range seeds {
		ends := h.d.Now().Add(ttl)
		if last := s.First.Add(repeatFor); !s.First.IsZero() && last.Before(ends) {
			ends = last
		}
		h.credits.give(iid, iid+"/notice/"+s.ID, v3auth.InteractionNotice, s, ends)
	}
}
