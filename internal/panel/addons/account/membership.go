package account

import (
	"context"
	"time"

	"mikan/internal/tgapi"
)

// memberTimeout is how long the panel waits for Telegram to tell of a member.
const memberTimeout = 3 * time.Second

// Channel is the bot's channel and who is in it (tgate.Gateway).
type Channel interface {
	ChannelConfig(ctx context.Context) tgapi.Channel
	Member(ctx context.Context, chat string, tgID int64, fresh bool) (bool, error)
}

// Membership is whether the account is in the channel of the service.
type Membership struct {
	Required bool    `json:"required" doc:"Без подписки на канал бот не показывает меню"`
	Member   *bool   `json:"member" doc:"null — Telegram не ответил или канал не задан"`
	URL      *string `json:"url" doc:"Ссылка, по которой вступают; null — канал не задан"`
}

// Member is the membership of the account tgID, by what the gateway knows of it lately; fresh asks
// Telegram past that, once in recheckEvery for an account. A channel that cannot be asked is told as
// member null, never as an error: nobody is locked out for the panel's trouble.
func (s *Service) Member(ctx context.Context, tgID int64, fresh bool) Membership {
	if s.d.Channel == nil {
		return Membership{}
	}
	ch := s.d.Channel.ChannelConfig(ctx)
	out := Membership{Required: ch.Gate()}
	if url := ch.Link(); url != "" {
		out.URL = &url
	}
	if ch.Chat == "" {
		return out
	}
	ask := func(ctx context.Context) *bool {
		ctx, cancel := context.WithTimeout(ctx, memberTimeout)
		defer cancel()
		in, err := s.d.Channel.Member(ctx, ch.Chat, tgID, fresh)
		if err != nil {
			return nil // the gateway has logged why
		}
		return &in
	}
	if fresh {
		out.Member = s.d.Rechecks.ask(ctx, tgID, s.d.Now(), ask)
	} else {
		out.Member = ask(ctx)
	}
	return out
}
