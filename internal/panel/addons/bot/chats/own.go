package chats

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/bottext"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
)

// ownChat is a chat the panel uses itself, as its setting names it: a number or an @name, whose number
// Telegram tells (Service.numbered), 0 until it does. With a thread it is that topic of the chat alone.
type ownChat struct {
	chat   string
	thread int64
	id     int64
}

// covers: a grant of the topic thread, 0 for all of them, lets in where the panel writes.
func (o ownChat) covers(thread int64) bool {
	return o.thread == 0 || thread == 0 || o.thread == thread
}

type ownChats []ownChat

// has: the chat of the number id is one of these, for a grant of its topic thread. Its public names tell
// it where the number of a name is not known.
func (o ownChats) has(id, thread int64, names ...string) bool {
	number := strconv.FormatInt(id, 10)
	return slices.ContainsFunc(o, func(own ownChat) bool {
		name, named := strings.CutPrefix(own.chat, "@")
		switch {
		case !own.covers(thread):
			return false
		case !named:
			return own.chat == number
		case own.id != 0:
			return own.id == id
		}
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
	})
}

// own are the chats no addon posts to (§8.9): the admin's, the group of the alerts or its topic, the
// channel of the status, and the channel that subscribers must join, for the bot or the free plan.
func (s *Service) own(ctx context.Context) (ownChats, error) {
	var out ownChats
	add := func(chat string, thread int64) {
		if chat != "" {
			out = append(out, ownChat{chat: chat, thread: thread})
		}
	}
	admin, err := s.adminChat(ctx)
	if err != nil {
		return nil, err
	}
	if admin != 0 {
		add(strconv.FormatInt(admin, 10), 0)
	}
	alerts, _, err := settings.Get[infraalerts.AlertsConfig](ctx, s.d.Settings, infraalerts.KeyConfig)
	if err != nil {
		return nil, fmt.Errorf("chats: the chats of the alerts: %w", err)
	}
	add(alerts.GroupChat, alerts.GroupThread)
	add(alerts.PublicChannel, 0)
	bot, _, err := settings.Get[bottext.Config](ctx, s.d.Settings, tgate.KeyConfig)
	if err != nil {
		return nil, fmt.Errorf("chats: the channel of the bot: %w", err)
	}
	pay, err := billing.LoadConfig(ctx, s.d.Settings)
	if err != nil {
		return nil, fmt.Errorf("chats: what the free plan asks: %w", err)
	}
	if bot.Channel.Required || pay.FreeCondition == billing.FreeChannel {
		add(bot.Channel.Chat, 0)
	}
	return out, nil
}

// adminChat is the private chat the panel's alerts go to, 0 for none.
func (s *Service) adminChat(ctx context.Context) (int64, error) {
	chat, _, err := settings.Get[int64](ctx, s.d.Settings, tgate.KeyInfraAdminChat)
	if err != nil {
		return 0, fmt.Errorf("chats: the admin's chat: %w", err)
	}
	return chat, nil
}
