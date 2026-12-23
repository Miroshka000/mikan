package telegrambot

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/pace"
	"mikan/internal/tgapi"
)

// A message from an ad's link is startCommand and the campaign's code, with its prefix.
const (
	startCommand   = "/start "
	campaignPrefix = "c_"
)

// Update takes a message or a press of a private chat. ctx carries the interaction and the keys of
// this very update (App.FromUpdate) and outlives the call: the screen is drawn when the chat's turn
// comes. acc is the handle of the account, "" for an update of a chat of many, which is passed over;
// link is what the panel linked by the update, nil for nothing.
//
// What goes wrong is told in the chat. An error means that ctx ended: the update is to come again.
func (b *Bot) Update(ctx context.Context, up tgapi.Update, acc string, link *bot.Link) error {
	switch {
	case acc == "":
	case up.CallbackQuery != nil && up.CallbackQuery.Message != nil:
		b.onPress(ctx, acc, up.CallbackQuery)
	case up.Message != nil && up.Message.From != nil:
		b.onMessage(ctx, acc, up.Message, link)
	}
	return ctx.Err()
}

// onPress puts the screen of the button in the place of the message it is under. The spinner on
// the button stops at once.
func (b *Bot) onPress(ctx context.Context, acc string, q *tgapi.CallbackQuery) {
	b.d.Go(func() { b.answer(ctx, q.ID) })
	o := order{asker: asker{acc: acc, chat: q.Message.Chat.ID}, message: q.Message.MessageID, data: q.Data}
	// What a tap changes happens now, only its screen may wait.
	if r, arg := b.routeOf(q.Data); r.act != nil {
		o.data, o.notice, o.from = b.act(ctx, o.asker, r, arg)
	}
	b.show(ctx, o)
}

// answerTries and answerWaitMax bound the answer to a press: one that comes later stops no spinner.
const (
	answerTries   = 3
	answerWaitMax = 5 * time.Second
)

// answer stops the spinner of a press. In a burst of them the proxy refuses some for a moment.
func (b *Bot) answer(ctx context.Context, press string) {
	for range answerTries {
		var refused *tgapi.APIError
		if err := b.d.Client.Answer(ctx, press, ""); !errors.As(err, &refused) || refused.Code != http.StatusTooManyRequests || refused.RetryAfter > answerWaitMax {
			return
		}
		if !pace.Sleep(ctx, refused.RetryAfter) {
			return
		}
	}
}

// act does what a tap changes and tells which screen comes after it.
func (b *Bot) act(ctx context.Context, who asker, r route, arg string) (next, notice string, t *Turn) {
	r.ungated = true // the channel stands in front of screens alone
	t, err := b.turn(ctx, who, r, nil)
	if err == nil {
		next, notice, err = r.act(ctx, b, t, arg)
	}
	next, notice = b.outcome(next, notice, err)
	return next, notice, t
}

// outcome is the screen after an action and the line over it: the menu when the action names no
// screen, and a failure is never silent.
func (b *Bot) outcome(next, notice string, err error) (string, string) {
	if err != nil {
		b.d.Log.Warn("what a tap or a message asked for is not done", "err", err)
		if notice == "" {
			notice = b.words().TryAgain
		}
	}
	if next == "" {
		next = cmdMenu
	}
	return next, notice
}

// onMessage: every message brings the main menu back to the bottom of the chat, with what the
// panel linked by it. An open top-up takes its amount and its screenshot first.
func (b *Bot) onMessage(ctx context.Context, acc string, m *tgapi.Message, link *bot.Link) {
	o := order{asker: asker{acc: acc, chat: m.Chat.ID}, data: cmdMenu, link: link}
	t, err := b.open(ctx, o.asker, nil)
	if err != nil {
		b.d.Log.Warn("the setup of the bot", "err", err) // the screen asks again, and tells when that fails too
	}
	o.from = t
	if t != nil && t.Cfg.CleanChat {
		b.d.Outbox.Reply(o.chat, "", 1, func(ctx context.Context, c *tgapi.Client) error { return c.Delete(ctx, m.Chat.ID, m.MessageID) })
	}
	if link == nil {
		o.data, o.notice = b.takeMessage(ctx, acc, t, m)
	}
	b.show(ctx, o)
}

// takeMessage does what a message that linked nothing asks for, and tells which screen comes after it
// with which line on top. t is nil when the panel did not give the setup.
func (b *Bot) takeMessage(ctx context.Context, acc string, t *Turn, m *tgapi.Message) (next, notice string) {
	code, started := startCode(m.Text)
	switch {
	case started && strings.HasPrefix(code, campaignPrefix):
		// An ad's link: the account counts to the campaign, the menu greets it as usual.
		if err := b.d.API.TagCampaign(ctx, acc, code); err != nil {
			b.d.Log.Warn("campaign", "err", err)
		}
	case started:
		// The panel takes the codes of its own out of the message: this one is nobody's.
		return cmdMenu, b.words().LinkInvalid
	case !topupWants(m):
	case t == nil:
		// Nobody has looked at it: a menu as ever would pass for a transfer that is taken.
		return cmdMenu, b.words().TryAgain
	default:
		next, notice, err := topupMessage(ctx, b, t, m)
		return b.outcome(next, notice, err)
	}
	return cmdMenu, ""
}

// startCode is what the link that brought the message has after start=, false for any other message.
func startCode(text string) (string, bool) {
	code, ok := strings.CutPrefix(strings.TrimSpace(text), startCommand)
	return strings.TrimSpace(code), ok
}
