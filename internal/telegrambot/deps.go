package telegrambot

import (
	"log/slog"
	"time"

	"mikan/internal/tgapi"
)

// Deps is what the bot works with.
type Deps struct {
	API API
	// Client and Outbox lead to the panel's proxy of the Bot API. The panel keeps to Telegram's
	// limits; the outbox is here for a chat's order and for a newer screen to replace one that waits.
	Client *tgapi.Client
	Outbox *tgapi.Outbox
	Status Status
	// Go runs f as work the process waits for before it stops: what must not hold up the updates.
	Go  func(f func())
	Log *slog.Logger
	Now func() time.Time
}

// Status is the addon's card in the admin panel, as *addon.Ctx has it.
type Status interface {
	// Degraded shows the trouble code with a message by language until Recovered with the same code.
	Degraded(code string, message map[string]string)
	Recovered(code string)
}
