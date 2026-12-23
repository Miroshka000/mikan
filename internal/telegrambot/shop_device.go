package telegrambot

import "context"

// deviceScreen is "e": one more device for the subscription shown.
func deviceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// deviceInvoiceScreen is "ep:<method>": its invoice.
func deviceInvoiceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
