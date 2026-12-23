package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// BotMessage is a message of the bot by its chat and number.
type BotMessage struct{ Chat, ID int64 }

// KeptMessage is what is known of a message an installation may name: whose it is, and the topic of a forum
// the installation sent it to, 0 for none.
type KeptMessage struct {
	Source rules.Source
	Thread int64
}

// BotMessages is addon_bot_messages: whose messages an installation may name in its calls (§8.2).
type BotMessages struct {
	q *db.Queries
}

// NewBotMessages keeps the messages through q.
func NewBotMessages(q *db.Queries) *BotMessages { return &BotMessages{q: q} }

// Add notes the messages ids of chat as iid's, sent by it or come to it at at.
func (b *BotMessages) Add(ctx context.Context, iid string, chat int64, ids []int64, as KeptMessage, at time.Time) error {
	var err error
	switch as.Source {
	case rules.Own:
		err = b.q.AddAddonOwnMessages(ctx, db.AddAddonOwnMessagesParams{Iid: iid, ChatID: chat, ThreadID: as.Thread, MessageIds: ids, At: at.Unix()})
	case rules.Incoming:
		err = b.q.AddAddonIncomingMessages(ctx, db.AddAddonIncomingMessagesParams{Iid: iid, ChatID: chat, MessageIds: ids, At: at.Unix()})
	default:
		return fmt.Errorf("v3store: messages of source %q are not kept", as.Source)
	}
	if err != nil {
		return fmt.Errorf("v3store: note the messages of %q: %w", iid, err)
	}
	return nil
}

// AddPicture notes an incoming message with a picture, by the ids Telegram gave the file.
func (b *BotMessages) AddPicture(ctx context.Context, iid string, m BotMessage, fileID, uniqueID string, at time.Time) error {
	if err := b.q.AddAddonIncomingPicture(ctx, db.AddAddonIncomingPictureParams{
		Iid: iid, ChatID: m.Chat, MessageID: m.ID, FileID: fileID, FileUniqueID: uniqueID, At: at.Unix(),
	}); err != nil {
		return fmt.Errorf("v3store: note a picture that came to %q: %w", iid, err)
	}
	return nil
}

// Picture is the picture of m, a message that came to iid and that it may still name at now, by the ids
// Telegram gave its file; v3auth.ErrNotFound: m is none, or has no picture.
func (b *BotMessages) Picture(ctx context.Context, iid string, m BotMessage, now time.Time) (fileID, uniqueID string, err error) {
	row, err := b.q.GetAddonIncomingPicture(ctx, db.GetAddonIncomingPictureParams{Iid: iid, ChatID: m.Chat, MessageID: m.ID,
		Since: now.Add(-rules.Limits.IncomingKeep).Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", v3auth.ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("v3store: a picture that came to %q: %w", iid, err)
	}
	return row.FileID, row.FileUniqueID, nil
}

// Known are those of the messages that iid may name at now.
func (b *BotMessages) Known(ctx context.Context, iid string, messages []BotMessage, now time.Time) (map[BotMessage]KeptMessage, error) {
	p := db.ListAddonBotMessagesParams{Iid: iid, Since: now.Add(-rules.Limits.IncomingKeep).Unix()}
	for _, m := range messages {
		p.ChatIds, p.MessageIds = append(p.ChatIds, m.Chat), append(p.MessageIds, m.ID)
	}
	rows, err := b.q.ListAddonBotMessages(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("v3store: the messages of %q: %w", iid, err)
	}
	out := make(map[BotMessage]KeptMessage, len(rows))
	for _, row := range rows {
		m := BotMessage{Chat: row.ChatID, ID: row.MessageID}
		// The menu of a chat that is an incoming message as well is the holder's own.
		if out[m].Source != rules.Own {
			out[m] = KeptMessage{Source: rules.Source(row.Kind), Thread: row.ThreadID}
		}
	}
	return out, nil
}

// sweepBotMessages deletes the messages past their terms: the incoming ones, and an installation's
// own but for the last of each chat.
func sweepBotMessages(ctx context.Context, q *db.Queries, now time.Time) error {
	own := func(private bool, keep int) error {
		return sweep(ctx, "messages sent as the bot", func(ctx context.Context) (int64, error) {
			return q.PruneAddonOwnMessages(ctx, db.PruneAddonOwnMessagesParams{
				Before: now.Add(-rules.Limits.OwnKeep).Unix(), Private: private, Keep: int32(keep), Batch: sweepBatch,
			})
		})
	}
	return errors.Join(
		sweep(ctx, "messages that came to the bot", func(ctx context.Context) (int64, error) {
			return q.PruneAddonIncomingMessages(ctx, db.PruneAddonIncomingMessagesParams{Before: now.Add(-rules.Limits.IncomingKeep).Unix(), Batch: sweepBatch})
		}),
		own(true, rules.Limits.OwnContacts),
		own(false, rules.Limits.OwnGranted),
	)
}
