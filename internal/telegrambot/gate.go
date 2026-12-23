package telegrambot

import (
	"context"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

const cmdChannelCheck = "gc"

// inChannel tells whether the account may pass the channel's screen by what the panel says of it. An
// unknown answer lets it pass: nobody is locked out for a trouble of the panel's.
func inChannel(m *api.Membership) bool {
	return m == nil || !m.Required || m.Member == nil || *m.Member
}

// channelScreen stands in front of every screen that is not ungated.
func channelScreen(t *Turn) Screen {
	return Screen{HTML: t.WithNotice(t.Text(TextChannel, 0, map[string]string{"brand": t.Service.Brand})),
		Keyboard: &tgapi.Keyboard{InlineKeyboard: t.channelRows(cmdChannelCheck)}}
}

// channelRows are the link to join the channel and a check that leads to data.
func (t *Turn) channelRows(data string) [][]tgapi.Button {
	var rows [][]tgapi.Button
	if ch := t.Cfg.Channel; ch != nil && ch.URL != "" {
		rows = append(rows, []tgapi.Button{{Text: t.W.ChannelJoin, URL: ch.URL}})
	}
	return append(rows, []tgapi.Button{{Text: t.W.ChannelCheck, CallbackData: data}})
}

// channelCheckScreen is "gc": the channel asked past the cache, then the menu.
func channelCheckScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	if !t.gated() {
		return b.Home(ctx, t)
	}
	member, err := b.d.API.Membership(ctx, t.Acc, true)
	if err != nil {
		b.d.Log.Warn("whether an account is in the channel", "err", err)
		return b.Home(ctx, t)
	}
	if !inChannel(&member) {
		t.Notice = t.W.ChannelNotYet
		return channelScreen(t), nil
	}
	return b.Home(ctx, t)
}
