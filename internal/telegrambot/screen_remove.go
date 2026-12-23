package telegrambot

import (
	"context"
	"fmt"
)

// removeSubscription is "rm" for the subscription shown and "rd:<user>", a button of the bot of
// 2.x, for that one. The panel asks the owner itself and takes the subscription off the account
// once they say yes.
func removeSubscription(ctx context.Context, b *Bot, t *Turn, arg string) (next, notice string, err error) {
	s := t.Current()
	if arg != "" {
		s = t.owned(arg)
	}
	if s == nil {
		return cmdMenu, "", nil
	}
	switch err := b.d.API.Unlink(ctx, s.User); {
	case goneFor(err):
		return cmdMenu, "", nil
	case err != nil:
		return "s", "", err
	}
	return "s", fmt.Sprintf(t.W.RemoveAsked, t.NameOf(s)), nil
}
