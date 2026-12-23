package telegrambot

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/tgapi"
)

// order is a screen for a chat that waits for its turn.
type order struct {
	asker
	message int64  // the message to draw it in, 0 for a new menu
	data    string // the button that leads to it
	notice  string
	link    *bot.Link // what the panel linked by the message
	from    *Turn     // what the update has read already, nil for nothing
	unasked bool      // it follows a notice: nobody waits for it
}

// menuAfterNotice sends the menu anew and removes the one there was, so that the chat keeps one at the
// bottom. One that fails is for the journal alone: "try again" under the thanks for a payment would read
// as a payment that failed. ctx is that of the notice, with its interaction.
func (b *Bot) menuAfterNotice(ctx context.Context, who asker) {
	// The menu waits for the chat's turn, and ctx ends with the notice.
	b.show(context.WithoutCancel(ctx), order{asker: who, data: cmdMenu, unasked: true})
}

// show has the outbox draw the screen. A newer order for the same message, or for a new menu,
// takes the place of one that waits.
func (b *Bot) show(ctx context.Context, o order) {
	chat := strconv.FormatInt(o.chat, 10)
	key, cost := "menu:"+chat, 2.0
	switch {
	case o.unasked:
		key = "unasked:" + chat // it takes the place of no screen the subscriber waits for
	case o.message != 0:
		key, cost = "edit:"+chat+":"+strconv.FormatInt(o.message, 10), 1
	}
	r, arg := b.routeOf(o.data)
	p := &parcel{b: b, sorry: b.sorry, unasked: o.unasked,
		open: func(ctx context.Context) (*Turn, error) { return b.turn(ctx, o.asker, r, o.from) },
		draw: func(ctx context.Context, t *Turn) (Screen, error) {
			t.Notice = o.notice
			if o.link != nil {
				t.Notice = linkNotice(t, o.link)
			}
			return b.screen(ctx, t, r, arg)
		}}
	place := &menuPlace{b: b, asker: o.asker, message: o.message, aside: r.aside}
	p.put = place.put
	b.d.Outbox.Reply(o.chat, key, cost, func(outbox context.Context, c *tgapi.Client) error {
		ctx, done := joined(ctx, outbox)
		defer done()
		return p.deliver(ctx, c)
	})
}

// Tell sends a message that is no menu, a notice, and returns once it is sent or is not to be. draw
// has a turn without an account: the panel is asked for the setup and the service alone.
func (b *Bot) Tell(ctx context.Context, chat int64, silent bool, draw func(t *Turn) (Screen, error)) error {
	return b.await(ctx, chat, &parcel{b: b,
		open: func(ctx context.Context) (*Turn, error) { return b.open(ctx, asker{chat: chat}, nil) },
		draw: func(_ context.Context, t *Turn) (Screen, error) { return draw(t) },
		put: func(ctx context.Context, c *tgapi.Client, _ *Turn, s Screen) error {
			_, err := c.Send(ctx, chat, s.HTML, s.Keyboard, silent)
			return err
		}})
}

// await puts p into the chat as a notice and returns once it is there or is not to be.
func (b *Bot) await(ctx context.Context, chat int64, p *parcel) error {
	sent := make(chan error, 1)
	b.d.Outbox.Notice(chat, func(outbox context.Context, c *tgapi.Client) error {
		ctx, done := joined(ctx, outbox)
		defer done()
		return p.deliver(ctx, c)
	}, func(err error) { sent <- err })
	select {
	case err := <-sent:
		return err
	case <-b.d.Outbox.Stopped():
		return context.Canceled
	case <-ctx.Done():
		return ctx.Err()
	}
}

// joined is ctx, with its values, until the outbox stops.
func joined(ctx, outbox context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(outbox, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// sorry is the screen of a panel that did not answer, or refused all the others.
func (b *Bot) sorry() Screen {
	w := b.words()
	return Screen{HTML: safe(w.TryAgain), Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: w.Back, CallbackData: cmdMenu}}}}}
}

// menuPlace is where a screen goes: into the message of the button, or a new one that becomes the
// chat's menu.
type menuPlace struct {
	b *Bot
	asker
	message int64
	aside   bool // the message is no menu
}

func (m *menuPlace) put(ctx context.Context, c *tgapi.Client, t *Turn, s Screen) error {
	if m.message != 0 {
		err := c.Edit(ctx, m.chat, m.message, s.HTML, s.Keyboard)
		if err == nil {
			if !m.aside && (t == nil || t.menuMessage() != m.message) {
				m.become(ctx, c, t, m.message)
			}
			return nil
		}
		if _, refused := refusedWords(err); refused || !final(err) {
			return forOutbox(err)
		}
		// Too old to edit, gone, or sent by another bot of the panel: a new message instead.
		m.message = 0
	}
	sent, err := c.Send(ctx, m.chat, s.HTML, s.Keyboard, false)
	if err != nil {
		return forOutbox(err)
	}
	if m.aside {
		return nil
	}
	m.become(ctx, c, t, sent.MessageID)
	return nil
}

// become makes message the chat's menu: the one before it goes, and the panel is told which it is, for
// the next one to remove it. A notice whose button was pressed becomes one too.
func (m *menuPlace) become(ctx context.Context, c *tgapi.Client, t *Turn, message int64) {
	if t != nil {
		if old := t.menuMessage(); old != 0 && old != message {
			_ = c.Delete(ctx, m.chat, old) // it may be gone or too old
		}
	}
	if err := m.b.d.API.SetMenu(ctx, m.acc, message); err != nil {
		m.b.d.Log.Warn("the menu message is not remembered", "err", err)
	}
}

// final: sending the same again changes nothing.
func final(err error) bool {
	var refused *tgapi.APIError
	return errors.As(err, &refused) && refused.Code != http.StatusTooManyRequests && !unanswered(refused)
}

// unanswered: the proxy did not reach Telegram, or it failed. The proxy makes a call once, so it is for
// the bot to make it again.
func unanswered(e *tgapi.APIError) bool { return e.Code >= http.StatusInternalServerError }

// forOutbox is err as the outbox is to take it: it gives a screen up at any *tgapi.APIError but a 429, and
// sends it again after any other error. A menu that did come may come twice then, which is better than
// none.
func forOutbox(err error) error {
	var e *tgapi.APIError
	if errors.As(err, &e) && unanswered(e) {
		return errors.New(e.Error())
	}
	return err
}
