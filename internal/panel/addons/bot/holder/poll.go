package holder

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

const (
	// maxBatch is the most updates a getUpdates gives, and how many without limit, as Telegram has it.
	maxBatch = 100
	// maxWait is the longest a getUpdates waits for an update.
	maxWait = 50 * time.Second
)

// PollQuery are the parameters of getUpdates; numbers out of their range are taken to its end.
type PollQuery struct {
	// Offset confirms the updates below it that were given; a negative one leaves only so many of
	// the last. 0 confirms nothing.
	Offset int64
	// Limit is how many updates to give at most; 0: 100.
	Limit int
	// Timeout is how long to wait when there are none.
	Timeout time.Duration
	// AllowedUpdates are the types to give; empty: all.
	AllowedUpdates []string
}

// within is q with its numbers in their ranges.
func (q PollQuery) within() PollQuery {
	q.Offset = max(q.Offset, -math.MaxInt32)
	if q.Limit <= 0 || q.Limit > maxBatch {
		q.Limit = maxBatch
	}
	q.Timeout = min(max(q.Timeout, 0), maxWait)
	return q
}

// Poll is getUpdates of the installation p, which its bot token let in: each update as the addon may
// see it with the field mikan. The refusals are *v3auth.Problem: 403 scope_denied when another addon
// holds the bot, grant_suspended when p's grant ended, the moment it does while Poll waits.
// ErrConflict: another getUpdates of p came after this one. ErrStopping: the panel stops.
func (h *Holder) Poll(ctx context.Context, p v3auth.Principal, q PollQuery) ([]json.RawMessage, error) {
	ctx, done := h.calls.enter(ctx, p.IID, true)
	defer done()
	updates, err := h.poll(ctx, p, q.within())
	if ctx.Err() != nil {
		// Whatever was found: it was not confirmed, so the next getUpdates gives it.
		return nil, context.Cause(ctx)
	}
	if err == nil {
		h.CountRead(p.IID, len(updates))
	}
	return updates, err
}

func (h *Holder) poll(ctx context.Context, p v3auth.Principal, q PollQuery) ([]json.RawMessage, error) {
	expired := time.NewTimer(q.Timeout)
	defer expired.Stop()
	if err := h.confirm(ctx, p, q); err != nil {
		return nil, err
	}
	for {
		// Taken before the look: what is stored after it ends the wait.
		news := h.news.Wait()
		found, err := h.updates.List(ctx, p.IID, max(q.Offset, 0), q.AllowedUpdates, int32(q.Limit))
		if err != nil {
			return nil, err
		}
		if len(found) > 0 {
			return h.handOut(ctx, p, found)
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-expired.C:
			return []json.RawMessage{}, nil
		case <-news:
		}
	}
}

// Drop forgets the updates that wait for p: deleteWebhook with drop_pending_updates. The refusals are
// Poll's.
func (h *Holder) Drop(ctx context.Context, p v3auth.Principal) error {
	if err := h.open(ctx, p); err != nil {
		return err
	}
	return h.updates.Drop(ctx, p.IID)
}

// Admit refuses a call of p that does not hold the bot now, or may not act; the refusals are Poll's.
// Asked after Track, it sees a suspension that Revoke came too early for.
func (h *Holder) Admit(ctx context.Context, p v3auth.Principal) error {
	_, err := h.admitted(ctx, p)
	return err
}

func (h *Holder) admitted(ctx context.Context, p v3auth.Principal) (v3store.BotHolder, error) {
	holder, err := h.current(ctx, p.Digest)
	switch {
	case errors.Is(err, v3auth.ErrNotFound) || err == nil && holder.IID != p.IID:
		return holder, refuse(addonauth.CodeScopeDenied)
	case err != nil:
		return holder, err
	case !holder.Active:
		return holder, refuse(addonauth.CodeGrantSuspended)
	}
	return holder, nil
}

// open checks that p holds the bot and has its buffer whole: the official bot gets the updates that
// came while nobody held it.
func (h *Holder) open(ctx context.Context, p v3auth.Principal) error {
	holder, err := h.admitted(ctx, p)
	if err != nil {
		return err
	}
	if holder.Unheld && holder.Tier == addonauth.TierOfficial {
		return h.takeUnheld(ctx, p.IID)
	}
	return nil
}

// confirm checks that p holds the bot and forgets the updates q confirms, and those of the types it does
// not ask for: Telegram keeps none of them either, and they would leave no room for the others.
func (h *Holder) confirm(ctx context.Context, p v3auth.Principal, q PollQuery) error {
	if err := h.open(ctx, p); err != nil {
		return err
	}
	if q.Offset > 0 || len(q.AllowedUpdates) > 0 {
		if err := h.updates.Ack(ctx, p.IID, q.Offset, q.AllowedUpdates); err != nil {
			return err
		}
	}
	if q.Offset < 0 {
		return h.updates.KeepLast(ctx, p.IID, -q.Offset)
	}
	return nil
}

// pressOf is the id of the press an update is, "" of any other.
func pressOf(update json.RawMessage) string {
	var up struct {
		Press struct {
			ID string `json:"id"`
		} `json:"callback_query"`
	}
	_ = json.Unmarshal(update, &up) // the panel has read it before it kept it
	return up.Press.ID
}

// handOut gives p the updates found with an interaction each. The number of its statements does not
// depend on theirs.
func (h *Holder) handOut(ctx context.Context, p v3auth.Principal, found []v3store.HeldUpdate) ([]json.RawMessage, error) {
	ids, seeds := make([]int64, len(found)), make([]Seed, len(found))
	for i, u := range found {
		ids[i], seeds[i] = u.ID, Seed{ID: strconv.FormatInt(u.ID, 10), TgID: u.TgID, First: u.DeliveredAt, Press: pressOf(u.Body)}
	}
	var issued []Issued
	err := h.d.Store.TxRC(ctx, func(q *db.Queries) error {
		err := h.updates.HandOut(ctx, q, p.IID, p.Digest, ids, h.d.Now())
		if err == nil {
			issued, err = h.Issue(ctx, q, p.IID, v3auth.InteractionBot, seeds, updateTTL)
		}
		return err
	})
	if errors.Is(err, v3auth.ErrNotFound) {
		return nil, refuse(addonauth.CodeGrantSuspended)
	}
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, len(found))
	for i, u := range found {
		if out[i], err = withMikan(u.Body, mikanField{Account: issued[i].Account, Interaction: issued[i].Interaction, Link: u.Link}); err != nil {
			return nil, err
		}
	}
	return out, nil
}
