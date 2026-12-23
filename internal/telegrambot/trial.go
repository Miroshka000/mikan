package telegrambot

import "context"

// trialScreen is "tr": it gives the free trial, or shows the ways to pay for a priced one.
func trialScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// trialInvoiceScreen is "tp:<method>": the invoice of the trial.
func trialInvoiceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
