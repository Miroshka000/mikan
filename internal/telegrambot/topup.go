package telegrambot

import (
	"context"

	"mikan/internal/tgapi"
)

// topupScreen is "bt": what the open top-up still lacks.
func topupScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}

// startTopup is "bt": it opens a top-up.
func startTopup(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}

// nameTopupAmount is "ba:<minor units>": the amount of the top-up.
func nameTopupAmount(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}

// cancelTopup is "bx".
func cancelTopup(_ context.Context, _ *Bot, _ *Turn, _ string) (next, notice string, err error) {
	return cmdMenu, "", nil
}

// topupWants tells, without asking the panel, whether an open top-up may have a use for the
// message: an amount or a picture.
func topupWants(_ *tgapi.Message) bool { return false }

// topupMessage takes such a message. next is the screen after it, "" when the message is not for a
// top-up and the chat goes on as usual. t has no account (Bot.Expand).
func topupMessage(_ context.Context, _ *Bot, _ *Turn, _ *tgapi.Message) (next, notice string, err error) {
	return "", "", nil
}
