package holder

import (
	"context"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
)

// Closed: chat is the panel's own, which no holder gets updates of or writes to, whoever it is: the
// private chat of the infrastructure admin, where the alerts and the backups go (§8.2).
func (h *Holder) Closed(ctx context.Context, chat int64) (bool, error) {
	admin, ok, err := settings.Get[int64](ctx, h.d.Settings, tgate.KeyInfraAdminChat)
	if err != nil {
		return false, err
	}
	return ok && admin != 0 && admin == chat, nil
}
