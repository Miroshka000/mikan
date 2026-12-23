package telegrambot

import (
	"context"
	"strconv"

	"mikan/internal/tgapi"
)

// switchScreen is "w": the account's subscriptions, to show another one.
func switchScreen(_ context.Context, _ *Bot, t *Turn, _ string) (Screen, error) {
	shown := t.Current().User
	var rows [][]tgapi.Button
	for i := range t.Account.Subscriptions {
		s := &t.Account.Subscriptions[i]
		mark := ""
		if s.User == shown {
			mark = "✓ "
		}
		rows = append(rows, []tgapi.Button{{Text: mark + plain(t.NameOf(s)), CallbackData: "u:" + strconv.FormatInt(s.User, 10)}})
	}
	if t.CanBuyNew() {
		rows = append(rows, []tgapi.Button{{Text: t.W.BuyAnother, CallbackData: "b"}})
	}
	return Screen{HTML: t.WithNotice(t.W.SwitchTitle), Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, t.backRow(cmdMenu))}}, nil
}

// switchSubscription is "u:<user>": that subscription is the one shown.
func switchSubscription(ctx context.Context, b *Bot, t *Turn, arg string) (next, notice string, err error) {
	s := t.owned(arg)
	if s == nil {
		return cmdMenu, "", nil
	}
	return cmdMenu, "", b.d.API.SetCurrent(ctx, t.Acc, s.User)
}

// showing is the action of a notice's button, "<command>:<user>": that subscription becomes the one
// shown, and its screen next comes. One the account has no longer leads to the menu.
func showing(next string) action {
	return func(ctx context.Context, b *Bot, t *Turn, arg string) (string, string, error) {
		s := t.owned(arg)
		if s == nil {
			return cmdMenu, "", nil
		}
		if err := b.d.API.SetCurrent(ctx, t.Acc, s.User); err != nil {
			return cmdMenu, "", err
		}
		return next, "", nil
	}
}
