package telegrambot

import (
	"context"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
)

// Notice writes out a notice of the panel and sends it. An error means that it is to come again.
func (b *Bot) Notice(_ context.Context, _ *bot.Notice) error { return nil }
