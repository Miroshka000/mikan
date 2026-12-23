package telegrambot

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

// reissueState is what the subscriber may do about the link of user now, nil when the panel does
// not say: the screens then offer no new link.
func (b *Bot) reissueState(ctx context.Context, user int64) *api.ReissueState {
	state, err := b.d.API.ReissueState(ctx, user)
	if err != nil {
		b.d.Log.Warn("the rules of a new link", "err", err)
		return nil
	}
	return &state
}

// whyNoLink is why the subscriber gets no new link now, "" when they do.
func (b *Bot) whyNoLink(t *Turn, state *api.ReissueState) string {
	switch {
	case !state.Enabled:
		return t.W.NewLinkOff
	case state.NextAt != nil:
		return fmt.Sprintf(t.W.NewLinkWait, t.W.In(*state.NextAt, b.d.Now()))
	}
	return ""
}

// confirmReissueScreen is "rl": what a new link costs, before it is issued. When there is none to
// have, the subscription's screen says why.
func confirmReissueScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	s := t.Current()
	state := b.reissueState(ctx, s.User)
	if state == nil {
		return b.details(ctx, t, nil)
	}
	if why := b.whyNoLink(t, state); why != "" {
		t.Notice = why
		return b.details(ctx, t, state)
	}
	return Screen{HTML: t.WithNotice(safe(fmt.Sprintf(t.W.NewLinkConfirm, t.NameOf(s)))),
		Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{
			{Text: t.W.NewLinkYes, CallbackData: "rn:" + strconv.FormatInt(s.User, 10)}, {Text: t.W.Cancel, CallbackData: "s"}}}}}, nil
}

// reissueLink is "rn:<user>": a new link for that subscription, the one that was asked about and
// not the one shown now, and the screen to connect with it.
func reissueLink(ctx context.Context, b *Bot, t *Turn, arg string) (next, notice string, err error) {
	s := t.owned(arg)
	if s == nil {
		return cmdMenu, "", nil
	}
	err = b.d.API.Reissue(ctx, t.Acc, s.User)
	switch reason := refusedFor(err); {
	case err == nil:
		return b.toNewLink(ctx, t, s.User), t.W.NewLinkDone, nil
	case goneFor(err):
		return cmdMenu, "", nil
	case reason == refusedReissueOff:
		return "s", t.W.NewLinkOff, nil
	case reason == refusedReissueCooldown:
		if state := b.reissueState(ctx, s.User); state != nil && state.NextAt != nil {
			return "s", b.whyNoLink(t, state), nil
		}
		return "s", t.W.NewLinkLater, nil
	}
	return "s", t.W.NewLinkFailed, err
}

// toNewLink is the screen after a new link of user. The screen to connect has the link of the
// subscription shown: when that cannot be this one, the menu must do.
func (b *Bot) toNewLink(ctx context.Context, t *Turn, user int64) string {
	if t.Current().User == user {
		return "c"
	}
	if err := b.d.API.SetCurrent(ctx, t.Acc, user); err != nil {
		b.d.Log.Warn("the subscription with the new link is not shown", "err", err)
		return cmdMenu
	}
	return "c"
}
