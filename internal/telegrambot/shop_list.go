package telegrambot

import "context"

// buyScreen is "b": the tariffs for a new subscription.
func buyScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) { return b.Home(ctx, t) }

// renewScreen is "r": the tariffs to renew the subscription shown with.
func renewScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
