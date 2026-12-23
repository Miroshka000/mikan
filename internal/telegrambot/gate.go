package telegrambot

import (
	"context"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// inChannel tells whether the account may pass the channel's screen by what the panel says of it. An
// unknown answer lets it pass: nobody is locked out for a trouble of the panel's.
func inChannel(m *api.Membership) bool {
	return m == nil || !m.Required || m.Member == nil || *m.Member
}

// channelScreen stands in front of every screen that is not ungated.
func channelScreen(t *Turn) Screen {
	return Screen{HTML: t.WithNotice(t.Text(TextChannel, 0, map[string]string{"brand": t.Service.Brand}))}
}

// channelCheckScreen is "gc": the channel asked past the cache, then the menu.
func channelCheckScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.Home(ctx, t)
}
