package telegrambot

import "context"

// switchScreen is "w": the account's subscriptions, to show another one.
func switchScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// switchSubscription is "u:<user>": that subscription is the one shown.
func switchSubscription(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}
