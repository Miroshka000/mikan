package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime/debug"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/pace"
	"mikan/internal/telegrambot"
	"mikan/internal/tgapi"
)

const (
	kindNotice = "bot.notice"

	// finishTime is what the screens under way get after a stop: a second less than the SDK gives, for
	// the updates to be confirmed.
	finishTime  = 7 * time.Second
	confirmTime = time.Second
	// idleLook is how often a stop looks whether all is sent.
	idleLook = 20 * time.Millisecond

	dialTimeout = 10 * time.Second

	// screensAtOnce is how many chats have a screen drawn at once: some of them wait for a payment addon.
	screensAtOnce = 16
	// answersAtOnce is how many presses are answered at once beside the screens, as many as the panel has
	// under way for an addon.
	answersAtOnce = 32
	// connsToPanel are the connections for them and getUpdates. A burst of presses waits for one of these:
	// the panel closes a connection past its limit for an address, and the answer would be lost with it.
	connsToPanel = screensAtOnce + answersAtOnce + 1
)

// pauses are between calls that fail in a row.
var pauses = pace.Backoff{Base: time.Second, Max: time.Minute}

// holder is the bot's screens on the SDK: it takes the updates and the notices and lets a stop wait for
// what they began.
type holder struct {
	app    *addon.App
	client *tgapi.Client
	out    *tgapi.Outbox
	api    telegrambot.API
	bot    *telegrambot.Bot
	ready  chan struct{} // closed once the three above are there, never without the bot

	work   work
	grants bell // rings at a change of the grant
	// rest waits for d, less when wake or ctx end it; the tests shorten it, and finishTime.
	rest  func(ctx context.Context, d time.Duration, wake <-chan struct{})
	grace time.Duration
}

// newHolder sets app up. Without the bot, which the admin gave to another addon or to none yet, the addon
// works on with nothing to do: one that exits would be stopped by the host as a build that does not start,
// and the panel gives the bot back to an addon that runs. The host starts it anew with the token then.
func newHolder(app *addon.App) *holder {
	h := &holder{app: app, ready: make(chan struct{}), rest: rest, grace: finishTime}
	if base, token := app.BotAPI(); token != "" { // BotAPI has written what is missing
		h.client = tgapi.NewClient(base, token, toPanel())
		app.Go("updates", h.updates)
		app.Go("chats", h.chats)
	}
	app.Handle(kindNotice, h.notice)
	app.GrantChanged(func(*addon.Ctx) error {
		h.grants.ring()
		return nil
	})
	// The bot keeps nothing in the KV: there is nothing to bring to a new version.
	app.OnMigrate(func(*addon.Ctx, string) error { return nil })
	return h
}

// toPanel is the way to the proxy of the Bot API. It goes past HTTPS_PROXY of the container, which is
// for the hosts of egress and refuses the panel.
func toPanel() http.RoundTripper {
	return &http.Transport{
		DialContext:         (&net.Dialer{Timeout: dialTimeout}).DialContext,
		MaxConnsPerHost:     connsToPanel,
		MaxIdleConnsPerHost: connsToPanel,
		IdleConnTimeout:     time.Minute,
	}
}

// updates is the loop of getUpdates with the outbox beside it. After a stop it returns once the screens
// under way are sent.
func (h *holder) updates(c *addon.Ctx) error {
	life, end := outlive(c, h.grace)
	defer end()
	h.api = telegrambot.NewAPI(c.API)
	limits := tgapi.DefaultLimits
	limits.Workers, limits.Apart = screensAtOnce, true
	h.out = tgapi.NewOutbox(h.client, limits, time.Now, nil, func(err error) { c.Log.Warn("a message is not sent", "err", err) })
	h.bot = telegrambot.New(telegrambot.Deps{API: h.api, Client: h.client, Outbox: h.out, Status: c, Go: h.work.run, Log: c.Log, Now: time.Now})
	close(h.ready)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		h.out.Run(life)
	}()
	h.finish(life, c, h.poll(c))
	end()
	<-sent
	return nil
}

// poll takes the updates until c ends and gives the offset past the last one taken, 0 for none. The next
// getUpdates confirms an update, so one the bot has not taken comes again.
func (h *holder) poll(c *addon.Ctx) (offset int64) {
	for fails := 0; c.Err() == nil; {
		news := h.grants.next()
		ups, err := h.client.Updates(c, offset)
		if err != nil {
			if c.Err() == nil {
				c.Log.Warn("getUpdates", "err", err)
				h.rest(c, pauseAfter(err, fails), news)
				fails++
			}
			continue
		}
		fails = 0
		for _, up := range ups {
			if c.Err() != nil || !h.take(c, up) {
				return offset
			}
			offset = up.UpdateID + 1
		}
	}
	return offset
}

// take hands an update to the bot; false: the addon ended before the bot had it. An update that cannot
// be handled is passed over: it would stop the bot for everybody.
func (h *holder) take(c *addon.Ctx, up tgapi.Update) (taken bool) {
	defer func() {
		if p := recover(); p != nil {
			c.Log.Error("an update is passed over: its handler panicked", "update", up.UpdateID, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			taken = true
		}
	}()
	u, err := h.app.FromUpdate(up.Raw)
	if err != nil {
		c.Log.Error("an update is passed over", "update", up.UpdateID, "err", err)
		return true
	}
	var acc string
	var link *bot.Link
	if u.Subject != nil {
		acc, link = u.Subject.Account, u.Subject.Link
	}
	return h.bot.Update(u, up, acc, link) == nil
}

// finish waits for what the updates and the notices began, then confirms the updates taken: the next
// start draws none of them again. When the time is short they are not confirmed: a screen may come
// twice then, and none is lost.
func (h *holder) finish(life context.Context, c *addon.Ctx, offset int64) {
	for !h.idle() {
		if !pace.Sleep(life, idleLook) {
			c.Log.Warn("the addon stops before all is sent")
			return
		}
	}
	if offset == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(life, confirmTime)
	defer cancel()
	if err := h.client.Confirm(ctx, offset); err != nil {
		c.Log.Warn("the updates taken are not confirmed", "err", err)
	}
}

// idle: work is looked at on both sides of the outbox, as each may give the other something to do.
func (h *holder) idle() bool { return h.work.none() && h.out.Idle() && h.work.none() }

// chats sets the command menu and the button of the chats at the start and after a change of the grant,
// again until it goes through. Changes of the admin's setup the bot notices by itself.
func (h *holder) chats(c *addon.Ctx) error {
	if !h.opened(c) {
		return nil
	}
	for fails := 0; c.Err() == nil; {
		news := h.grants.next()
		// The bot may have been somebody else's in between, and what the chats show with it.
		h.bot.Forget()
		err := h.setUp(c)
		switch {
		case err == nil:
			fails = 0
			select {
			case <-news:
			case <-c.Done():
			}
		case c.Err() == nil:
			c.Log.Warn("set up the chats", "err", err)
			h.rest(c, pauseAfter(err, fails), news)
			fails++
		}
	}
	return nil
}

func (h *holder) setUp(ctx context.Context) error {
	cfg, err := h.api.Config(ctx)
	if err != nil {
		return err
	}
	return h.bot.SetUp(ctx, cfg)
}

// notice hands a notice to the bot with the id of its item, by which one that comes again is known. An
// error has it come again.
func (h *holder) notice(c *addon.Ctx, it *addon.Item) (any, error) {
	defer h.work.begin()()
	var n bot.Notice
	if json.Unmarshal(it.Body, &n) != nil {
		return nil, addon.Fail("bad_item", false, errors.New("the notice is not of its kind"))
	}
	if !h.opened(c) {
		return nil, c.Err()
	}
	return nil, h.bot.Notice(c, it.ID, &n)
}

// opened waits for the bot; false: ctx ended before.
func (h *holder) opened(ctx context.Context) bool {
	select {
	case <-h.ready:
		return true
	case <-ctx.Done():
		return false
	}
}

// pauseAfter is the pause after err, which follows fails others in a row. Without the right to the bot
// it is the longest at once: a change of the grant ends it.
func pauseAfter(err error, fails int) time.Duration {
	if shut(err) {
		return pauses.Max
	}
	var flood *tgapi.APIError
	if errors.As(err, &flood) && flood.RetryAfter > 0 {
		return flood.RetryAfter
	}
	return pauses.Next(fails)
}

// shut: the admin has taken the bot from the addon, or suspended it.
func shut(err error) bool {
	var ofBot *tgapi.APIError
	var ofAPI *api.Error
	switch {
	case errors.As(err, &ofBot):
		return ofBot.Code == http.StatusUnauthorized || ofBot.Code == http.StatusForbidden
	case errors.As(err, &ofAPI):
		return ofAPI.Status == http.StatusForbidden
	}
	return errors.Is(err, api.ErrScope)
}

func rest(ctx context.Context, d time.Duration, wake <-chan struct{}) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-wake:
	case <-t.C:
	}
}

// outlive is a context with the values of ctx that ends d after it, or by end.
func outlive(ctx context.Context, d time.Duration) (life context.Context, end context.CancelFunc) {
	life, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		pace.Sleep(life, d)
		cancel()
	})
	return life, func() {
		stop()
		cancel()
	}
}
