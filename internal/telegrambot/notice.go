package telegrambot

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/textutil"
	"mikan/internal/tgapi"
)

// The types of the notices with a rule of their own.
const (
	noticePaid       = "payment.paid"
	noticeTraffic100 = "traffic.100"
	noticeMoved      = "account.transfer.confirmed"
	noticeKept       = "account.transfer.declined"
)

// form is how a type of notices is told.
type form struct {
	// write is the message. It may have no account in its turn: the notice says it all.
	write func(t *Turn, n *bot.Notice) Screen
	// reminder: nobody waits for it, so it comes without a sound at night.
	reminder bool
	// menu is where the menu goes when the notice opens the account.
	menu menuOf
}

// menuOf is the menu that comes with a notice: it shows what has changed.
type menuOf int

const (
	menuNone  menuOf = iota
	menuAfter        // a message of its own, after the notice
	menuUnder        // in one message with the notice, which is a line over it
)

// forms are the notices the bot tells. A type a later panel may have is passed over.
var forms = map[string]form{
	noticePaid:         {write: paidNotice, menu: menuAfter},
	"payment.refunded": {write: refundedNotice, menu: menuAfter},
	"trial.not_given":  {write: trialNotGivenNotice},
	"user.expiring":    {write: reminderOf(TextExpiring), reminder: true},
	"user.expired":     {write: reminderOf(TextExpired), reminder: true},
	"traffic.90":       {write: trafficNotice(TextTraffic90), reminder: true},
	noticeTraffic100:   {write: trafficNotice(TextTrafficEnd), reminder: true},
	"balance.topup":    {write: topupNotice, menu: menuUnder},
	noticeMoved:        {write: movedNotice, menu: menuUnder},
	noticeKept:         {write: keptNotice},
}

// Notice writes out a notice of the panel and sends it. id is that of its item, the same in every
// delivery: one that has been sent is not sent again. ctx carries the interaction of the notice, if
// it has one; without it nothing is asked of the account.
//
// An error means that the notice was not sent and is to come again. A chat that refuses it for good,
// such as of who blocked the bot, is no error.
func (b *Bot) Notice(ctx context.Context, id string, n *bot.Notice) error {
	f, known := forms[n.Type]
	switch {
	case !known, n.TgID == 0, b.told.has(id):
		return nil
	case n.Type == noticePaid && n.User == nil:
		return nil // a subscription that is gone has nothing to be thanked for
	}
	acc := ""
	if n.Interaction != nil && n.Account != nil {
		acc = *n.Account
	}
	if ofUnlink(n) {
		b.unlinked(ctx, id, acc, n)
		return nil
	}
	if n.Type == noticePaid && acc != "" {
		// The menu and the buttons are then about what was paid for. The word of the money goes
		// without it too.
		if err := b.d.API.SetCurrent(ctx, acc, *n.User); err != nil {
			b.d.Log.Warn("the subscription paid for is not the one the chat shows", "err", err)
		}
	}
	if err := b.tellNotice(ctx, f, acc, n); err != nil {
		if !refusedForGood(err) {
			return err
		}
		b.d.Log.Warn("a notice is refused for good", "type", n.Type, "err", err)
		return nil
	}
	b.told.add(id)
	if f.menu == menuAfter && acc != "" {
		b.menuAfterNotice(ctx, asker{acc: acc, chat: n.TgID})
	}
	return nil
}

// ofUnlink: the account answered whether its own subscription goes off it, which comes by the types of a
// transfer. The notice has a state when the subscription is the account's after the answer.
func ofUnlink(n *bot.Notice) bool {
	return n.Type == noticeMoved && n.State == nil || n.Type == noticeKept && n.State != nil
}

// unlinked handles the answer n to an unlinking. The panel has written it in the place of its question,
// so nothing is told twice; a subscription that has gone leaves the menu.
func (b *Bot) unlinked(ctx context.Context, id, acc string, n *bot.Notice) {
	b.told.add(id)
	if n.Type == noticeMoved && acc != "" {
		b.menuAfterNotice(ctx, asker{acc: acc, chat: n.TgID})
	}
}

// tellNotice sends the message of n and returns once it is there or is not to be.
func (b *Bot) tellNotice(ctx context.Context, f form, acc string, n *bot.Notice) error {
	if f.menu == menuUnder && acc != "" {
		return b.tellOverMenu(ctx, asker{acc: acc, chat: n.TgID}, func(t *Turn) string { return f.write(t, n).HTML })
	}
	silent := false
	if f.reminder {
		s, err := b.recentSetup(ctx)
		if err != nil {
			return err
		}
		silent = s.cfg.QuietNight.has(b.d.Now())
	}
	return b.Tell(ctx, n.TgID, silent, func(t *Turn) (Screen, error) { return f.write(t, n), nil })
}

// tellOverMenu sends a new menu with line on top, HTML. Unlike that of menuAfterNotice it is told when it
// does not go through, and no newer menu takes its place: the line is said nowhere else. When the account
// does not open, as for an interaction that is over, the line goes alone.
func (b *Bot) tellOverMenu(ctx context.Context, who asker, line func(t *Turn) string) error {
	r := b.routes[cmdMenu]
	place := &menuPlace{b: b, asker: who}
	alone := false
	noMenu := func(err error) {
		alone = true
		b.d.Log.Warn("a notice goes without the menu", "err", err)
	}
	return b.await(ctx, who.chat, &parcel{b: b,
		open: func(ctx context.Context) (*Turn, error) {
			t, err := b.turn(ctx, who, r, nil)
			if err == nil || ctx.Err() != nil {
				return t, err
			}
			noMenu(err)
			return b.open(ctx, who, nil)
		},
		draw: func(ctx context.Context, t *Turn) (Screen, error) {
			if !alone {
				s, err := b.screen(ctx, t, r, "")
				if err == nil {
					s.HTML = line(t) + "\n\n" + s.HTML
					return s, nil
				}
				noMenu(err)
			}
			return Screen{HTML: line(t)}, nil
		},
		put: func(ctx context.Context, c *tgapi.Client, t *Turn, s Screen) error {
			if alone {
				_, err := c.Send(ctx, who.chat, s.HTML, nil, false)
				return err
			}
			return place.put(ctx, c, t, s)
		}})
}

// refusedForGood: the chat or the message is refused, and would be again. Any other answer, such as
// of a proxy that restarts, may be another one the next time.
func refusedForGood(err error) bool {
	var refused *tgapi.APIError
	return errors.As(err, &refused) && (refused.Code == http.StatusBadRequest || refused.Code == http.StatusForbidden)
}

// has tells whether now is in the night; without one it never is.
func (n *Night) has(now time.Time) bool {
	if n == nil {
		return false
	}
	zone, err := time.LoadLocation(n.TZ)
	if err != nil { // the container may have no zones: that of the panel's dates
		zone = textutil.Zone
	}
	h := now.In(zone).Hour()
	if n.From > n.To {
		return h >= n.From || h < n.To
	}
	return h >= n.From && h < n.To
}

// toldMax is how many notices are remembered: more than the panel gives at once.
const toldMax = 256

// toldNotices are the ids of the last notices sent. One comes again when its ack is lost.
type toldNotices struct {
	mu  sync.Mutex
	ids []string // the oldest first
}

func (n *toldNotices) has(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Contains(n.ids, id)
}

func (n *toldNotices) add(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.ids) == toldMax {
		n.ids = slices.Delete(n.ids, 0, 1)
	}
	n.ids = append(n.ids, id)
}
