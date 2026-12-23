package telegrambot

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/tgapi"
)

// parcel is a screen on its way to a chat. The outbox may deliver it more than once, when Telegram
// asks to wait or does not answer: it is drawn the first time only.
type parcel struct {
	b    *Bot
	open func(ctx context.Context) (*Turn, error)
	draw func(ctx context.Context, t *Turn) (Screen, error)
	put  func(ctx context.Context, c *tgapi.Client, t *Turn, s Screen) error
	// sorry is what goes when there is nothing else to show; nil: the failure is the answer.
	sorry func() Screen
	// unasked: a screen that cannot be drawn is left out, for the journal alone.
	unasked bool

	screen *Screen
	turn   *Turn // nil when the panel did not answer
	failed bool  // screen is sorry
}

// deliver draws the screen and puts it into the chat. One the panel refuses for its words is drawn
// again once without those of the admin's.
func (p *parcel) deliver(ctx context.Context, c *tgapi.Client) error {
	if p.screen == nil {
		t, err := safely(p.b, func() (*Turn, error) { return p.open(ctx) })
		if err := p.redraw(ctx, t, err); err != nil {
			return err
		}
	}
	for p.screen != nil {
		err := p.put(ctx, c, p.turn, *p.screen)
		if err == nil {
			if !p.failed {
				p.b.mended(p.turn.has)
			}
			return nil
		}
		hint, refused := refusedWords(err)
		if !refused || p.failed {
			return err
		}
		err = p.b.withoutWords(p.turn, hint, err)
		if err := p.redraw(ctx, p.turn, err); err != nil {
			return err
		}
	}
	return nil // it is left out
}

// redraw draws the screen from t, or sorry when that fails or err did already. An unasked one is then
// nil.
func (p *parcel) redraw(ctx context.Context, t *Turn, err error) error {
	p.turn = t
	if err == nil {
		var s Screen
		if s, err = safely(p.b, func() (Screen, error) { return p.draw(ctx, t) }); err == nil {
			p.screen = &s
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p.sorry == nil {
		return err
	}
	p.b.d.Log.Warn("a screen is not drawn", "err", err)
	if p.unasked {
		p.screen = nil
		return nil
	}
	s := p.sorry()
	p.screen, p.failed = &s, true
	return nil
}

// refusedWords tells the panel's refusal of a message for what is in it, with the place and the
// reason, from every other.
func refusedWords(err error) (hint string, refused bool) {
	var e *tgapi.APIError
	if !errors.As(err, &e) {
		return "", false
	}
	code, hint, _ := strings.Cut(e.Description, ":")
	switch addonauth.Code(code) {
	case addonauth.CodeLinkHostDenied, addonauth.CodePlaceholderDenied, addonauth.CodeMessageTooLong:
		return hint, true
	}
	return "", false
}

// errPanic is a screen whose drawing panicked.
var errPanic = errors.New("the drawing of a screen panicked")

// safely is do with a panic for an error. The outbox draws the screens, and a panic there would end the bot
// with all it has yet to send; the notice at fault would come again after each start.
func safely[T any](b *Bot, do func() (T, error)) (out T, err error) {
	defer func() {
		if p := recover(); p != nil {
			b.d.Log.Error("a screen panicked", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = errPanic
		}
	}()
	return do()
}
