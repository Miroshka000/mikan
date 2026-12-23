package addon

import (
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
)

// BotAPI is the address of the Bot API and the token, for any framework that takes both: the
// requests go to <base>/bot<token>/<method>. They are the panel's, and it passes the calls on to
// Telegram. The token is a credential and lives as long as the container.
//
// Both are "" when the addon is not the holder of the bot; the journal says what is missing.
func (a *App) BotAPI() (base, token string) {
	base = os.Getenv("MIKAN_BOT_API")
	if base == "" {
		base = a.options.panel
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	secret, err := session.ReadBotToken(a.options.bootstrap)
	if err == nil && base == "" {
		err = errors.New("MIKAN_BOT_API is not set")
	}
	if err != nil {
		a.options.log.Error("the addon has no bot: the manifest asks for bot:holder and the admin chooses the holder", "reason", err)
		return "", ""
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	return base, secret.Reveal()
}

// FromUpdate is the Ctx to handle an update of Telegram with, as the panel gave it by getUpdates or
// to a framework. By its interaction the calls reach the subscriber's account; the keys of the
// changes are made of update_id, so an update that is handled again changes nothing twice.
//
// Subject is nil for an update of a group, which the panel says nothing of. The Ctx lives on while
// the addon stops, for the time a handler has. Before Run has a session there is none.
func (a *App) FromUpdate(update json.RawMessage) (*Ctx, error) {
	r := a.live.Load()
	if r == nil {
		return nil, errors.New("FromUpdate: the addon does not run yet")
	}
	u, err := bot.ParseUpdate(update)
	if err != nil {
		return nil, err
	}
	c, err := r.context(item.With(r.handling, item.Update(u.ID, u.Interaction)), r.log.With("update", u.ID))
	if err != nil {
		return nil, err
	}
	if u.Account != "" {
		c.Subject = &Subject{Account: u.Account, Link: u.Link}
	}
	return c, nil
}
