package botpanel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"mikan/internal/panel/model"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbot"
	"mikan/internal/tgapi"
)

// The admin's new link of a subscription, told to its owner in Telegram. The panel sends it
// itself, through the bot's outbox, and waits for Telegram's answer, so that the admin panel
// says at once whether the message went.

// Why the message did not go, by the codes the admin panel shows; a bot that is off or not
// running is tgate.ErrOff.
var (
	// ErrNotLinked: no Telegram account is linked to the subscription.
	ErrNotLinked = errors.New("tg_not_linked")
	// ErrBlocked: Telegram refused it for good (its 403): the subscriber blocked the bot or
	// deleted the account.
	ErrBlocked = errors.New("tg_blocked")
	// ErrNotSent: any other refusal or failure, or no answer from Telegram in time.
	ErrNotSent = errors.New("tg_send_failed")
)

// reissuedWait is how long the admin waits for Telegram's answer. A message that is late
// still goes: the outbox keeps it, and the subscriber needs the link (a var for the tests).
var reissuedWait = 10 * time.Second

// SendReissued tells the owner of subscription userID in Telegram that the subscription has
// a new link: the link it has now, in the admin's words, with the subscription page's
// button. The link is reissued already and the caller holds no transaction or lock: only
// this waits for Telegram, up to reissuedWait.
func (p *Panel) SendReissued(ctx context.Context, userID int64) error {
	out := p.d.Outbox()
	if out == nil {
		return tgate.ErrOff
	}
	chat, err := p.d.Backend.Owner(ctx, userID)
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, model.ErrNotFound):
		return ErrNotLinked
	case err != nil:
		return fmt.Errorf("%w: the subscription's account: %w", ErrNotSent, err)
	}
	u, err := p.d.Backend.User(ctx, userID)
	if err != nil {
		return fmt.Errorf("%w: the subscription: %w", ErrNotSent, err)
	}
	text, kb, silent := tgbot.ReissuedMessage(ctx, p.d.Backend, p.d.Log, p.Config(ctx), u, p.d.Now())
	// The outbox calls done once, also after the wait is over: the channel keeps that answer.
	done := make(chan error, 1)
	out.Notice(chat, func(ctx context.Context, c *tgapi.Client) error {
		_, err := c.Send(ctx, chat, text, kb, silent)
		return err
	}, func(err error) { done <- err })
	wait := time.NewTimer(reissuedWait)
	defer wait.Stop()
	select {
	case err := <-done:
		return sendError(err)
	case <-out.Stopped():
		// A message that was out when the bot stopped had its answer before the stop.
		select {
		case err := <-done:
			return sendError(err)
		default:
			return tgate.ErrOff
		}
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrNotSent, ctx.Err())
	case <-wait.C:
		return fmt.Errorf("%w: no answer from Telegram in %s", ErrNotSent, reissuedWait)
	}
}

// sendError is the outbox's answer about the message as the admin is told it; nil: it went.
// Only Telegram's code and words go into the error: never the message, its link or the
// way to Telegram.
func sendError(err error) error {
	var ae *tgapi.APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae) && ae.Code == http.StatusForbidden:
		return ErrBlocked
	case errors.As(err, &ae):
		return fmt.Errorf("%w: telegram %d: %s", ErrNotSent, ae.Code, ae.Description)
	case errors.Is(err, context.Canceled):
		// Dropped from the queue as the bot stopped.
		return tgate.ErrOff
	case errors.Is(err, tgapi.ErrUnreachable):
		return fmt.Errorf("%w: %w", ErrNotSent, tgapi.ErrUnreachable)
	}
	return fmt.Errorf("%w: %w", ErrNotSent, err)
}
