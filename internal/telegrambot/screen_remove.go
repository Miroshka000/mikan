package telegrambot

import "context"

// removeSubscription is "rm" for the subscription shown and "rd:<user>" for that one: the panel asks for the yes.
func removeSubscription(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}
