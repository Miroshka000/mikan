package telegrambot

import "context"

// connectScreen is "c": the link of the subscription and how to add it to an app.
func connectScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
