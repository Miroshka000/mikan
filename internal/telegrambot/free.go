package telegrambot

import "context"

// freePlanScreen is "fp": it gives the free plan.
func freePlanScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
