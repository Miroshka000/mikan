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
	return l.messages.Add(ctx, iid, chat, ids, source, l.now())
}

// Sources tells whose the messages are that iid may name; one it may not is not in the answer.
func (l *Ledger) Sources(ctx context.Context, iid string, messages []echo.Message) (map[echo.Message]rules.Source, error) {
	asked := make([]v3store.BotMessage, len(messages))
	for i, m := range messages {
		asked[i] = v3store.BotMessage(m)
	}
	found, err := l.messages.Sources(ctx, iid, asked, l.now())
	if err != nil {
		return nil, err
	}
	out := make(map[echo.Message]rules.Source, len(found))
	for m, source := range found {
		out[echo.Message(m)] = source
	}
	return out, nil
}

// Known implements echo.Ledger.
func (l *Ledger) Known(ctx context.Context, iid string, messages []echo.Message) (map[echo.Message]bool, error) {
	sources, err := l.Sources(ctx, iid, messages)
	if err != nil {
		return nil, err
	}
	known := make(map[echo.Message]bool, len(sources))
	for m := range sources {
		known[m] = true
	}
	return known, nil
}
