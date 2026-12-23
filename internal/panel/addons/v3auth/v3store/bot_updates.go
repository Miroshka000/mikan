package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// BotHolder is an installation whose grant holds the bot (§8.2).
type BotHolder struct {
	IID  string
	Tier addonauth.Tier
	// Active: it may act now with the build it was asked of.
	Active bool
	// Unheld: updates wait that came while no installation of protocol 3 held the bot.
	Unheld bool
}

// HeldUpdate is an update of the bot in the buffer of its holder: Body is as the addon may see it.
type HeldUpdate struct {
	ID   int64
	Body []byte
	// TgID is the account it is of, Kind the type it has in allowed_updates.
	TgID int64
	Kind string
	// Link is the JSON of what came of the subscriber's code or address; nil: there was none.
	Link json.RawMessage
	// DeliveredAt is when the holder got it first; zero: not yet.
	DeliveredAt time.Time
}

// RawUpdate is an update as Telegram sent it, kept while no installation held the bot.
type RawUpdate struct {
	ID   int64
	Body []byte
}

// BotUpdates is the buffer of the bot's updates (addon_updates) as its holder of protocol 3 has it.
type BotUpdates struct {
	q *db.Queries
}

// NewBotUpdates keeps the updates through q.
func NewBotUpdates(q *db.Queries) *BotUpdates { return &BotUpdates{q: q} }

// Holder is the installation iid as the holder of the bot, and whether it may act with the build of
// digest. ErrNotFound: iid is no installation of protocol 3 or no slot of its grant has bot:holder.
func (b *BotUpdates) Holder(ctx context.Context, iid, digest string) (BotHolder, error) {
	row, err := b.q.GetAddonBotHolder(ctx, db.GetAddonBotHolderParams{Iid: iid, Digest: digest})
	if errors.Is(err, sql.ErrNoRows) {
		return BotHolder{}, v3auth.ErrNotFound
	}
	if err != nil {
		return BotHolder{}, fmt.Errorf("v3store: the holder of the bot %q: %w", iid, err)
	}
	return BotHolder{IID: row.Iid, Tier: addonauth.Tier(row.Tier), Active: row.Active, Unheld: row.Unheld}, nil
}

// Count is how many updates wait for iid.
func (b *BotUpdates) Count(ctx context.Context, iid string) (int64, error) {
	n, err := b.q.CountHeldUpdates(ctx, iid)
	if err != nil {
		return 0, fmt.Errorf("v3store: count the updates of %q: %w", iid, err)
	}
	return n, nil
}

// Add puts an update that came at now into iid's buffer; one that is there already stays.
func (b *BotUpdates) Add(ctx context.Context, iid string, u HeldUpdate, now time.Time) error {
	if err := b.q.AddHeldUpdate(ctx, db.AddHeldUpdateParams{
		UpdateID: u.ID, Body: string(u.Body), CreatedAt: now.Unix(), Iid: iid, TgID: u.TgID, Kind: u.Kind, Link: string(u.Link),
	}); err != nil {
		return fmt.Errorf("v3store: keep an update of %q: %w", iid, err)
	}
	return nil
}

// Unheld are the first limit updates nobody holds, oldest first.
func (b *BotUpdates) Unheld(ctx context.Context, limit int32) ([]RawUpdate, error) {
	rows, err := b.q.ListUnheldUpdates(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("v3store: the updates nobody holds: %w", err)
	}
	out := make([]RawUpdate, len(rows))
	for i, row := range rows {
		out[i] = RawUpdate{ID: row.UpdateID, Body: []byte(row.Body)}
	}
	return out, nil
}

// Take gives iid an update nobody held, as u has it now.
func (b *BotUpdates) Take(ctx context.Context, iid string, u HeldUpdate) error {
	if err := b.q.TakeUnheldUpdate(ctx, db.TakeUnheldUpdateParams{
		Iid: iid, TgID: u.TgID, Kind: u.Kind, Body: string(u.Body), Link: string(u.Link), UpdateID: u.ID,
	}); err != nil {
		return fmt.Errorf("v3store: give %q an update nobody held: %w", iid, err)
	}
	return nil
}

// DropUnheld deletes an update nobody holds.
func (b *BotUpdates) DropUnheld(ctx context.Context, id int64) error {
	if err := b.q.DropUnheldUpdate(ctx, id); err != nil {
		return fmt.Errorf("v3store: drop an update nobody holds: %w", err)
	}
	return nil
}

// Ack deletes iid's updates below the id below: those it has got and, when it asks for kinds alone,
// those of any other.
func (b *BotUpdates) Ack(ctx context.Context, iid string, below int64, kinds []string) error {
	if err := b.q.AckHeldUpdates(ctx, db.AckHeldUpdatesParams{Iid: iid, Below: below, Kinds: append([]string{}, kinds...)}); err != nil {
		return fmt.Errorf("v3store: confirm the updates of %q: %w", iid, err)
	}
	return nil
}

// Drop deletes all of iid's updates.
func (b *BotUpdates) Drop(ctx context.Context, iid string) error {
	if err := b.q.DropHeldUpdates(ctx, iid); err != nil {
		return fmt.Errorf("v3store: drop the updates of %q: %w", iid, err)
	}
	return nil
}

// KeepLast deletes all of iid's updates but the last n; n is positive.
func (b *BotUpdates) KeepLast(ctx context.Context, iid string, n int64) error {
	keep := int32(min(n, math.MaxInt32))
	if err := b.q.KeepLastHeldUpdates(ctx, db.KeepLastHeldUpdatesParams{Iid: iid, Keep: keep}); err != nil {
		return fmt.Errorf("v3store: keep the last updates of %q: %w", iid, err)
	}
	return nil
}

// List are up to limit of iid's updates from the id from on, and of those below it that iid has not
// got yet, in the order of their ids, of kinds or, without any, of all.
func (b *BotUpdates) List(ctx context.Context, iid string, from int64, kinds []string, limit int32) ([]HeldUpdate, error) {
	rows, err := b.q.ListHeldUpdates(ctx, db.ListHeldUpdatesParams{Iid: iid, FromID: from, Kinds: append([]string{}, kinds...), Lim: limit})
	if err != nil {
		return nil, fmt.Errorf("v3store: the updates of %q: %w", iid, err)
	}
	out := make([]HeldUpdate, len(rows))
	for i, row := range rows {
		out[i] = HeldUpdate{ID: row.UpdateID, Body: []byte(row.Body), TgID: row.TgID, Kind: row.Kind}
		if row.Link != "" {
			out[i].Link = json.RawMessage(row.Link)
		}
		if row.DeliveredAt != 0 {
			out[i].DeliveredAt = time.Unix(row.DeliveredAt, 0)
		}
	}
	return out, nil
}

// HandOut notes in the transaction q that iid gets the updates ids at now, and their accounts among
// its contacts. The installation is held until q ends, so nothing it opens outlives a suspension.
// ErrNotFound: it may not act with the build of digest any more.
func (b *BotUpdates) HandOut(ctx context.Context, q *db.Queries, iid, digest string, ids []int64, now time.Time) error {
	_, err := q.LockAddonBotHolder(ctx, db.LockAddonBotHolderParams{Iid: iid, Digest: digest})
	if errors.Is(err, sql.ErrNoRows) {
		return v3auth.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("v3store: hold the holder of the bot %q: %w", iid, err)
	}
	if err := q.HandOutUpdates(ctx, db.HandOutUpdatesParams{Iid: iid, Ids: ids, Now: now.Unix()}); err != nil {
		return fmt.Errorf("v3store: hand out the updates of %q: %w", iid, err)
	}
	return nil
}
