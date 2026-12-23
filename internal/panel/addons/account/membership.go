package account

import (
	"context"
	"errors"
	"time"

	"mikan/internal/tgapi"
)

// memberTimeout is how long the panel waits for Telegram to tell of a member.
const memberTimeout = 3 * time.Second

// Channel is the bot's channel and who is in it (tgate.Gateway).
type Channel interface {
	ChannelConfig(ctx context.Context) tgapi.Channel
	// Seen: the account was in chat lately, by what the gateway remembers. Telegram is not asked.
	Seen(chat string, tgID int64) bool
	Member(ctx context.Context, chat string, tgID int64, fresh bool) (bool, error)
}

// Membership is whether the account is in the channel of the service.
type Membership struct {
	Required bool    `json:"required" doc:"Без подписки на канал бот не показывает меню"`
	Member   *bool   `json:"member" doc:"null — Telegram не ответил или канал не задан"`
	URL      *string `json:"url" doc:"Ссылка, по которой вступают; null — канал не задан"`
}

// errMemberUnknown: the channel cannot be asked whether the account is in it.
var errMemberUnknown = errors.New("account: whether the account is in the channel is not known")

// Member is the membership of the account tgID, by what the gateway knows of it lately; fresh goes past
// that. Telegram is asked once in recheckEvery for an account either way, as an addon calls at a rate of
// its own. A channel that cannot be asked is told as member null, never as an error: nobody is locked out
// for the panel's trouble.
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
	if !fresh && s.d.Channel.Seen(ch.Chat, tgID) {
		in := true
		out.Member = &in
		return out
	}
	out.Member = s.d.Rechecks.ask(ctx, membership{ch.Chat, tgID}, s.d.Now(), func(ctx context.Context) *bool {
		ctx, cancel := context.WithTimeout(ctx, memberTimeout)
		defer cancel()
		in, err := s.d.Channel.Member(ctx, ch.Chat, tgID, true)
		if err != nil {
			return nil // the gateway has logged why
		}
		return &in
	})
	return out
}

// inChannel is Member as the free plan asks of it (billing.MemberCheck).
func (s *Service) inChannel(ctx context.Context, tgID int64) (bool, error) {
	m := s.Member(ctx, tgID, false)
	if m.Member == nil {
		return false, errMemberUnknown
	}
	return *m.Member, nil
}
