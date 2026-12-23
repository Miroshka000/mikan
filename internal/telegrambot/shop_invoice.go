package telegrambot

import "context"

// buyInvoiceScreen is "pn:<tariff>:<method>": the invoice of a new subscription.
func buyInvoiceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// renewInvoiceScreen is "py:<tariff>:<method>": the invoice of a renewal.
func renewInvoiceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
