package telegrambot

import "context"

// subscriptionScreen is "s": the subscription shown and what may be done with it.
func subscriptionScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// pageScreen is "p:<button>": a page of the admin's.
func pageScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
