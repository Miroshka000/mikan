package telegrambot

import "context"

// buyTariffScreen is "tn:<tariff>": its terms or the ways to pay for a new subscription.
func buyTariffScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// renewTariffScreen is "t:<tariff>": its terms or the ways to pay for a renewal.
func renewTariffScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
