package botpanel

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbot"
	"mikan/internal/tgapi"
)

// Deps is what the panel's side of the bot needs.
type Deps struct {
	Backend Backend
	// Outbox is the running bot's outbox; nil while the bot is off.
	Outbox func() *tgapi.Outbox
	Log    *slog.Logger
	Now    func() time.Time
}

// Panel is the bot as the panel keeps it: the admin's setup and the broadcasts. The
// screens, the payment messages and the notices of the term and the traffic are the addon's
// (tgbot.Bot).
type Panel struct {
	d Deps

	mu    sync.Mutex
	bcast BroadcastProgress
}

// BroadcastProgress is the last broadcast as the admin panel shows it.
type BroadcastProgress struct {
	Total, Sent, Failed int
	Started             time.Time
}

// Active: some of it is still being sent.
func (p BroadcastProgress) Active() bool { return p.Sent+p.Failed < p.Total }

func New(d Deps) *Panel { return &Panel{d: d} }

// Config is the admin's setup, or the default one in the panel's default language.
func (p *Panel) Config(ctx context.Context) bottext.Config { return p.d.Backend.Config(ctx) }

// MiniAppURL is where the bot's Mini App opens; "" when Telegram could not load it.
func (p *Panel) MiniAppURL(ctx context.Context) string {
	return tgbot.MiniAppURL(ctx, p.d.Backend, p.Config(ctx))
}

// Brand is the service's name as the bot says it, and SupportURL the panel's support link when
// Telegram can open it, else "".
func (p *Panel) Brand(ctx context.Context) string { return tgbot.BrandOf(ctx, p.d.Backend) }

func (p *Panel) SupportURL(ctx context.Context) string { return tgbot.SupportURLOf(ctx, p.d.Backend) }

// ErrBusy: a broadcast is being sent; one at a time.
var ErrBusy = errors.New("broadcast_busy")

// Broadcast queues the admin's text for every account with a subscription and returns how
// many will get it. The outbox sends it at 20 messages a second at most, after the replies
// and the notices; the admin panel shows the progress.
func (p *Panel) Broadcast(ctx context.Context, text string) (int, error) {
	out := p.d.Outbox()
	if out == nil {
		return 0, tgate.ErrOff
	}
	p.mu.Lock()
	if p.bcast.Active() {
		p.mu.Unlock()
		return 0, ErrBusy
	}
	targets, err := p.d.Backend.BroadcastTargets(ctx)
	if err != nil {
		p.mu.Unlock()
		return 0, err
	}
	p.bcast = BroadcastProgress{Total: len(targets), Started: p.d.Now()}
	p.mu.Unlock()
	body := bottext.Render(text, map[string]string{"brand": tgbot.BrandOf(ctx, p.d.Backend)})
	queue := func(chat int64) {
		out.Bulk(chat, func(ctx context.Context, c *tgapi.Client) error {
			_, err := c.Send(ctx, chat, body, nil, false)
			return err
		}, func(err error) {
			p.mu.Lock()
			if err == nil {
				p.bcast.Sent++
			} else {
				p.bcast.Failed++
			}
			p.mu.Unlock()
		})
	}
	// The outbox sends 20 a second; queueing everyone at once would keep a message and a
	// closure per account in memory for as long as that takes. A first batch goes in now,
	// the rest as the lane drains.
	first := min(len(targets), bulkBatch)
	for _, chat := range targets[:first] {
		queue(chat)
	}
	if rest := targets[first:]; len(rest) > 0 {
		go p.feed(out, rest, queue)
	}
	return len(targets), nil
}

// bulkBatch is how many broadcast messages wait in the outbox; feed tops the lane up when
// fewer than bulkLow are left. They are few: an addon's own message stands behind them in the same
// lane, and after a while there its call gets a 429 or is given up.
const (
	bulkBatch = 20
	bulkLow   = 10
	// feedEvery is how often feed looks at the lane, well within the time bulkLow messages take.
	feedEvery = 50 * time.Millisecond
)

// feed queues the rest of a broadcast in batches as the outbox sends. If the outbox stops
// (the bot is reloaded or switched off) what is left is counted as failed, so the progress
// ends.
func (p *Panel) feed(out *tgapi.Outbox, rest []int64, queue func(chat int64)) {
	t := time.NewTicker(feedEvery)
	defer t.Stop()
	for len(rest) > 0 {
		select {
		case <-out.Stopped():
			p.mu.Lock()
			p.bcast.Failed += len(rest)
			p.mu.Unlock()
			return
		case <-t.C:
		}
		if out.BulkPending() > bulkLow {
			continue
		}
		n := min(len(rest), bulkBatch)
		for _, chat := range rest[:n] {
			queue(chat)
		}
		rest = rest[n:]
	}
}

// Progress is the last broadcast.
func (p *Panel) Progress() BroadcastProgress {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bcast
}
