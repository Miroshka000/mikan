package botpanel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbot"
	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
)

// The link of a subscription, sent to its owner in Telegram: a new one the admin issued, or the one
// it has when the addon that holds the bot asks, which never sees the link. The panel sends it
// itself, through the bot's outbox, and waits for Telegram's answer, so that who asked hears at
// once whether the message went.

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
	// ErrLate: no answer from Telegram in time. It comes with ErrNotSent, but the message waits in
	// the outbox and may still go.
	ErrLate = errors.New("no answer from Telegram")
)

// reissuedWait is how long who asked waits for Telegram's answer. A message that is late
// still goes: the outbox keeps it, and the subscriber needs the link (a var for the tests).
var reissuedWait = 10 * time.Second

// SendReissued tells the owner of subscription userID in Telegram that the subscription has
// a new link: the link it has now, in the admin's words, with the subscription page's
// button. The link is reissued already and the caller holds no transaction or lock: only
// this waits for Telegram, up to reissuedWait.
func (p *Panel) SendReissued(ctx context.Context, userID int64) error {
	return p.sendLink(ctx, userID, p.owner, reissuedMessage)
}

// QueueReissued is SendReissued for whoever does not wait for Telegram: a subscriber who asked for the
// new link through an addon. A message that did not go is logged, unless the bot is off or the
// subscriber cannot be written to.
func (p *Panel) QueueReissued(ctx context.Context, userID int64) {
	told := func(err error) {
		if err != nil && !errors.Is(err, tgate.ErrOff) && !errors.Is(err, ErrNotLinked) && !errors.Is(err, ErrBlocked) {
			p.d.Log.Warn("telegram: the new link not sent", "user", userID, "err", err)
		}
	}
	out := p.d.Outbox()
	if out == nil {
		return
	}
	told(p.queueLink(ctx, out, userID, p.owner, reissuedMessage, func(err error) { told(sendError(err)) }))
}

// SendLink sends the owner of subscription userID the link it has now, with how to add it to an
// app and the subscription page's button. An owner the bot cannot write to is ErrNotLinked, who
// never wrote to it, or ErrBlocked. It waits for Telegram as SendReissued does.
func (p *Panel) SendLink(ctx context.Context, userID int64) error {
	return p.sendLink(ctx, userID, p.reachableOwner, linkMessage)
}

// owner is the Telegram account of subscription userID; ErrNotLinked: it has none.
func (p *Panel) owner(ctx context.Context, userID int64) (int64, error) {
	chat, err := p.d.Backend.Owner(ctx, userID)
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, model.ErrNotFound):
		return 0, ErrNotLinked
	case err != nil:
		return 0, fmt.Errorf("%w: the subscription's account: %w", ErrNotSent, err)
	}
	return chat, nil
}

// reachableOwner is the owner of subscription userID who wrote to the bot and did not block it.
func (p *Panel) reachableOwner(ctx context.Context, userID int64) (int64, error) {
	owner, err := p.owner(ctx, userID)
	if err != nil {
		return 0, err
	}
	chat, err := p.d.Backend.Chat(ctx, owner)
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, model.ErrNotFound):
		return 0, ErrNotLinked
	case err != nil:
		return 0, fmt.Errorf("%w: the account's chat: %w", ErrNotSent, err)
	case chat.Blocked != 0:
		return 0, ErrBlocked
	}
	return owner, nil
}

// linkWords makes the message with the link of u; silent: it comes without a sound.
type linkWords func(ctx context.Context, be tgbot.Backend, log *slog.Logger, cfg bottext.Config, u model.User, now time.Time) (text string, kb *tgapi.Keyboard, silent bool)

// sendLink sends the link of subscription userID to the account to names and waits for
// Telegram's answer.
func (p *Panel) sendLink(ctx context.Context, userID int64, to func(ctx context.Context, userID int64) (int64, error), words linkWords) error {
	out := p.d.Outbox()
	if out == nil {
		return tgate.ErrOff
	}
	// The outbox calls done once, also after the wait is over: the channel keeps that answer.
	done := make(chan error, 1)
	if err := p.queueLink(ctx, out, userID, to, words, func(err error) { done <- err }); err != nil {
		return err
	}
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
		return fmt.Errorf("%w: %w in %s", ErrNotSent, ErrLate, reissuedWait)
	}
}

// queueLink gives out the message with the link of subscription userID for the account to names; done
// is called with Telegram's answer, unless the bot stops before it.
func (p *Panel) queueLink(ctx context.Context, out *tgapi.Outbox, userID int64, to func(ctx context.Context, userID int64) (int64, error), words linkWords, done func(error)) error {
	chat, err := to(ctx, userID)
	if err != nil {
		return err
	}
	u, err := p.d.Backend.User(ctx, userID)
	if err != nil {
		return fmt.Errorf("%w: the subscription: %w", ErrNotSent, err)
	}
	if p.d.Backend.SubURL(ctx, u) == "" {
		return fmt.Errorf("%w: the panel has no public address", ErrNotSent)
	}
	text, kb, silent := words(ctx, p.d.Backend, p.d.Log, p.Config(ctx), u, p.d.Now())
	out.Notice(chat, func(ctx context.Context, c *tgapi.Client) error {
		_, err := c.Send(ctx, chat, text, kb, silent)
		return err
	}, done)
	return nil
}

// reissuedMessage tells the owner of u that the admin issued u a new link: the admin's text
// (or the built-in one) with the link u has now, and the subscription page's button while the
// bot shows the Mini App. silent: at night it comes without a sound, as the notices do.
func reissuedMessage(ctx context.Context, be tgbot.Backend, log *slog.Logger, cfg bottext.Config, u model.User, now time.Time) (text string, kb *tgapi.Keyboard, silent bool) {
	text = bottext.Render(cfg.Reissued(), tgbot.VarsOf(ctx, be, log, bottext.Words(cfg.Lang), u, now))
	return text, pageKeyboard(ctx, be, cfg), cfg.QuietNight && bottext.Night(now)
}

// linkMessage is the link of u and how to add it to an app, as the bot's «Connect» screen has it,
// under the name of u: an account may hold several. An addon may have given it, so it is no link. The admin's text about a new link does not
// do here, as it says that the old one is dead.
func linkMessage(ctx context.Context, be tgbot.Backend, _ *slog.Logger, cfg bottext.Config, u model.User, now time.Time) (text string, kb *tgapi.Keyboard, silent bool) {
	w := bottext.Words(cfg.Lang)
	text = "<b>" + html.EscapeString(fmt.Sprintf(w.SubTitle, tgtext.Unlinked(u.Name).Plain)) + "</b>\n\n" + fmt.Sprintf(w.ConnectText, html.EscapeString(be.SubURL(ctx, u)))
	return text, pageKeyboard(ctx, be, cfg), cfg.QuietNight && bottext.Night(now)
}

// pageKeyboard is the subscription page's button; nil: the bot does not show the Mini App.
func pageKeyboard(ctx context.Context, be tgbot.Backend, cfg bottext.Config) *tgapi.Keyboard {
	url := tgbot.MiniAppURL(ctx, be, cfg)
	if url == "" {
		return nil
	}
	return &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: cfg.LabelOf("app", bottext.Words(cfg.Lang).OpenPage),
		IconCustomEmojiID: cfg.IconOf("app"), WebApp: &tgapi.WebApp{URL: url}}}}}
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
