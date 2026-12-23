package telegrambot

import "context"

// devicesScreen is "d": the devices of the subscription.
func devicesScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// confirmUnbindScreen is "dc:<device>": whether to unbind it.
func confirmUnbindScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// unbindDevice is "du:<device>".
func unbindDevice(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}
