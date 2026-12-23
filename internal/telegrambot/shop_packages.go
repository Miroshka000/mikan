package telegrambot

import "context"

// packagesScreen is "x": the traffic packages for the subscription shown.
func packagesScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// packageScreen is "xk:<package>": the ways to pay for it.
func packageScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// packageInvoiceScreen is "xp:<package>:<method>": its invoice.
func packageInvoiceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// packagesOf is "xu:<user>", a button of a notice: the packages for that subscription.
func packagesOf(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}
