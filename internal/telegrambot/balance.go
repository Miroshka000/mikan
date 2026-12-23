package telegrambot

import "context"

// balanceScreen is "bl": what is on the balance and its latest changes.
func balanceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
