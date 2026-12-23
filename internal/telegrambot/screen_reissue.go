package telegrambot

import "context"

// confirmReissueScreen is "rl": what a new link costs, before it is issued.
func confirmReissueScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// reissueLink is "rn:<user>": a new link for that subscription.
func reissueLink(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}
