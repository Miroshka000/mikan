package tgbot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strconv"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/tgapi"
)

// The subscriber's own new link: a button on the subscription screen, a confirmation that
// says what stops working, and the new link right after. Callback data: rl confirm, rn:<user>
// reissue (the id goes with the button, as in rd, so that a tap after switching
// subscriptions reissues the one that was asked about).

// reissueState is what the subscriber may do about the link now; ok is false when the bot
// cannot reissue at all.
func (b *Bot) reissueState(ctx context.Context, u model.User) (model.ReissueState, bool) {
	st, err := b.d.Backend.ReissueState(ctx, u.ID)
	if err != nil {
		b.d.Log.Warn("telegram: reissue rules", "err", err)
		return st, false
	}
	return st, true
}

// reissueRow is the subscription screen's part about the link: the button while the rules
// allow it, and, while the limit is reached, the line that says when it is back. Nothing
// when only the admin reissues.
func (b *Bot) reissueRow(ctx context.Context, w *bottext.WordTable, u model.User) (button *tgapi.Button, line string) {
	st, ok := b.reissueState(ctx, u)
	if !ok || st.Rules.Off {
		return nil, ""
	}
	if !st.Next.IsZero() {
		return nil, html.EscapeString(fmt.Sprintf(w.NewLinkWait, w.In(st.Next, b.d.Now())))
	}
	return &tgapi.Button{Text: w.NewLink, CallbackData: "rl"}, ""
}

// reissueConfirm is "rl": what the new link costs, before it is done. The screen of a
// subscription that may not reissue now is the subscription screen with the reason.
func (b *Bot) reissueConfirm(ctx context.Context, w *bottext.WordTable, u model.User) (string, *tgapi.Keyboard, bool) {
	st, ok := b.reissueState(ctx, u)
	switch {
	case !ok:
		return "", nil, false
	case st.Rules.Off:
		return w.NewLinkOff, nil, false
	case !st.Next.IsZero():
		return fmt.Sprintf(w.NewLinkWait, w.In(st.Next, b.d.Now())), nil, false
	}
	return html.EscapeString(fmt.Sprintf(w.NewLinkConfirm, nameOf(u))), &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{
		{{Text: w.NewLinkYes, CallbackData: "rn:" + strconv.FormatInt(u.ID, 10)}, {Text: w.Cancel, CallbackData: "s"}}}}, true
}

// reissueAct is the tap "rn:<user>": a new link for that subscription of the account, and
// the connect screen with it. Only a subscription of the account is touched.
func (b *Bot) reissueAct(ctx context.Context, chat, id int64) (screen, notice string) {
	w := bottext.Words(b.config(ctx).Lang)
	list, _, _ := b.subs(ctx, chat)
	for _, s := range list {
		if s.ID != id {
			continue
		}
		err := b.d.Backend.Reissue(ctx, id)
		switch {
		case err == nil:
			// The connect screen shows the current subscription: the one just reissued.
			_ = b.d.Backend.SetCurrent(ctx, chat, id)
			b.d.Log.Info("telegram: the subscriber reissued their link", "user", id)
			return "c", w.NewLinkDone
		case errors.Is(err, model.ErrReissueCooldown):
			// Without the time the panel would say, w.In makes up an hour.
			if st, ok := b.reissueState(ctx, s); ok && !st.Next.IsZero() {
				return "s", fmt.Sprintf(w.NewLinkWait, w.In(st.Next, b.d.Now()))
			}
			return "s", w.NewLinkLater
		case errors.Is(err, model.ErrReissueOff):
			return "s", w.NewLinkOff
		case errors.Is(err, model.ErrNotFound):
			return "m", ""
		default:
			b.d.Log.Warn("telegram: link not reissued", "user", id, "err", err)
			return "s", w.NewLinkFailed
		}
	}
	return "m", ""
}
