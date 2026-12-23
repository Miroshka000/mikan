package holder

import (
	"context"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
)

// ClosedChat is the panel's own chat, which no holder gets updates or notices of or writes to, whoever
// it is: the private chat of the infrastructure admin, where the alerts and the backups go (§8.2).
// 0: there is none.
func ClosedChat(ctx context.Context, set *settings.Settings) (int64, error) {
	chat, _, err := settings.Get[int64](ctx, set, tgate.KeyInfraAdminChat)
	return chat, err
}

// Closed: chat is ClosedChat.
func (h *Holder) Closed(ctx context.Context, chat int64) (bool, error) {
	closed, err := ClosedChat(ctx, h.d.Settings)
	return err == nil && closed != 0 && closed == chat, err
}
