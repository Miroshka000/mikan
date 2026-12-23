package holder

import (
	"context"
	"time"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// Ledger knows the messages an installation may name in its calls: its own and those it got in
// updates, for their terms (rules.Limits).
type Ledger struct {
	messages *v3store.BotMessages
	now      func() time.Time
}

var _ echo.Ledger = (*Ledger)(nil)

// NewLedger keeps the ledger in messages.
func NewLedger(messages *v3store.BotMessages, now func() time.Time) *Ledger {
	return &Ledger{messages: messages, now: now}
}

// Record notes the messages ids of chat as iid's: those it sent (rules.Own) or got (rules.Incoming).
func (l *Ledger) Record(ctx context.Context, iid string, chat int64, ids []int64, source rules.Source) error {
	return l.messages.Add(ctx, iid, chat, ids, v3store.KeptMessage{Source: source}, l.now())
}

// Sent notes the messages ids iid sent to chat, to its topic thread unless that is 0.
func (l *Ledger) Sent(ctx context.Context, iid string, chat, thread int64, ids []int64) error {
	return l.messages.Add(ctx, iid, chat, ids, v3store.KeptMessage{Source: rules.Own, Thread: thread}, l.now())
}

// Kept is what the ledger has of those of the messages that iid may name.
func (l *Ledger) Kept(ctx context.Context, iid string, messages []echo.Message) (map[echo.Message]v3store.KeptMessage, error) {
	asked := make([]v3store.BotMessage, len(messages))
	for i, m := range messages {
		asked[i] = v3store.BotMessage(m)
	}
	found, err := l.messages.Known(ctx, iid, asked, l.now())
	if err != nil {
		return nil, err
	}
	out := make(map[echo.Message]v3store.KeptMessage, len(found))
	for m, kept := range found {
		out[echo.Message(m)] = kept
	}
	return out, nil
}

// Known implements echo.Ledger.
func (l *Ledger) Known(ctx context.Context, iid string, messages []echo.Message) (map[echo.Message]bool, error) {
	kept, err := l.Kept(ctx, iid, messages)
	if err != nil {
		return nil, err
	}
	known := make(map[echo.Message]bool, len(kept))
	for m := range kept {
		known[m] = true
	}
	return known, nil
}
