package holder

import (
	"context"
	"errors"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/settings"
)

// SlotKey is the setting naming the addon that holds the bot, by its id of protocol 2 or its iid;
// "" or absent: none, and the updates wait in the buffer for one (app/botaddon.go installs the
// official bot).
const SlotKey = "addons.bot"

// AutoBotKey is false once the admin removed the addon that answered in the bot: the panel
// stops installing the official one by itself until the admin turns the bot on again or
// installs a bot from the catalog. Absent means true.
const AutoBotKey = "addons.bot_auto"

// Slot is the addon the admin chose to hold the bot, whatever its grant; "": none.
func Slot(ctx context.Context, set *settings.Settings) (string, error) {
	id, _, err := settings.Get[string](ctx, set, SlotKey)
	return id, err
}

// Current is the installation of protocol 3 that holds the bot, a suspended one too: its updates
// wait for it. false: there is none, or the database does not say.
func (h *Holder) Current(ctx context.Context) (iid string, ok bool) {
	holder, err := h.current(ctx, "")
	if err != nil {
		if !errors.Is(err, v3auth.ErrNotFound) {
			h.d.Log.Warn("addons v3: the holder of the bot is not read", "err", err)
		}
		return "", false
	}
	return holder.IID, true
}

// current is the holder, asked whether it may act with the build of digest. v3auth.ErrNotFound: no
// installation of protocol 3 holds the bot.
func (h *Holder) current(ctx context.Context, digest string) (v3store.BotHolder, error) {
	iid, err := Slot(ctx, h.d.Settings)
	if err != nil {
		return v3store.BotHolder{}, err
	}
	if iid == "" {
		return v3store.BotHolder{}, v3auth.ErrNotFound
	}
	return h.updates.Holder(ctx, iid, digest)
}
