package telegrambot

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
)

// Turn is what a screen is drawn from and an action works with: the panel as one update found it.
type Turn struct {
	Cfg     BotConfig
	W       *bottext.WordTable
	Account api.Account // with the sections the route asks for
	Service Service
	Shop    api.Shop // of a route with shop
	Acc     string   // the handle of the account, for the calls
	Chat    int64
	// Notice is a line over the screen, plain text: what became of the tap or the message.
	Notice string

	expand string            // the sections Account has
	bare   bool              // drawn again without the admin's words
	used   map[string]string // the admin's words the screen has, as he wrote them, by name
}

// asker is who an update is from.
type asker struct {
	acc  string
	chat int64
}

// setupFresh is how long what is told without an account goes by a setup read before. No interaction comes
// with it, so its reads count in the rate of the addon (§4.6), and a thousand reminders would leave
// nothing of that for the rest.
const setupFresh = time.Second

// setup is what every turn begins with.
type setup struct {
	cfg     BotConfig
	service Service
	at      time.Time // when it was read
}

func (b *Bot) readSetup(ctx context.Context) (s setup, err error) {
	s.at = b.d.Now()
	if s.cfg, err = b.config(ctx); err != nil {
		return setup{}, err
	}
	s.service, err = b.d.API.Service(ctx)
	return s, err
}

// recentSetup is the setup read within setupFresh, or as it is now.
func (b *Bot) recentSetup(ctx context.Context) (setup, error) {
	b.mu.Lock()
	recent := b.recent
	b.mu.Unlock()
	if !recent.at.IsZero() && b.d.Now().Sub(recent.at) < setupFresh {
		return recent, nil
	}
	s, err := b.readSetup(ctx)
	if err != nil {
		return setup{}, err
	}
	b.mu.Lock()
	b.recent = s
	b.mu.Unlock()
	return s, nil
}

// open begins a turn: the bot's setup and the service. from is a turn of the same update to take
// them from, nil to ask the panel.
func (b *Bot) open(ctx context.Context, who asker, from *Turn) (*Turn, error) {
	t := &Turn{Acc: who.acc, Chat: who.chat, used: map[string]string{}}
	if from != nil {
		t.Cfg, t.Service = from.Cfg, from.Service
	} else {
		read := b.readSetup
		if who.acc == "" {
			read = b.recentSetup
		}
		s, err := read(ctx)
		if err != nil {
			return nil, err
		}
		t.Cfg, t.Service = s.cfg, s.service
	}
	t.W = bottext.Words(t.Cfg.Lang)
	return t, nil
}

// turn is the snapshot for route r.
func (b *Bot) turn(ctx context.Context, who asker, r route, from *Turn) (*Turn, error) {
	t, err := b.open(ctx, who, from)
	if err != nil {
		return nil, err
	}
	expand := r.expand
	if t.gated() && !r.ungated {
		expand = also(expand, sectionMembership)
	}
	if err := b.Expand(ctx, t, expand); err != nil {
		return nil, err
	}
	if r.shop {
		if t.Shop, err = b.d.API.Shop(ctx); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// gated: the admin lets nobody past the channel's screen who is not in the channel.
func (t *Turn) gated() bool { return t.Cfg.Channel != nil && t.Cfg.Channel.Required }

// Expand reads the account anew when the turn lacks a section of expand: a screen that leads to
// another one may need more than its own route has.
func (b *Bot) Expand(ctx context.Context, t *Turn, expand string) error {
	want := also(t.expand, expand)
	if want == t.expand {
		return nil
	}
	account, err := b.d.API.Account(ctx, t.Acc, want)
	if err != nil {
		return err
	}
	t.Account, t.expand = account, want
	b.mended(noDescription(account.Offers))
	return nil
}

// also is the list have with the sections of more it lacks.
func also(have, more string) string {
	for section := range strings.SplitSeq(more, ",") {
		if section == "" || strings.Contains(","+have+",", ","+section+",") {
			continue
		}
		if have != "" {
			have += ","
		}
		have += section
	}
	return have
}

// Current is the subscription the chat shows, nil for an account without any.
func (t *Turn) Current() *api.AccountSubscription {
	if t.Account.Current != nil {
		if s := t.Subscription(*t.Account.Current); s != nil {
			return s
		}
	}
	if len(t.Account.Subscriptions) == 0 {
		return nil
	}
	return &t.Account.Subscriptions[0]
}

// Subscription is that of the account with the id user, nil when it has none such: a button of an
// old message may name one that is no longer here.
func (t *Turn) Subscription(user int64) *api.AccountSubscription {
	for i := range t.Account.Subscriptions {
		if t.Account.Subscriptions[i].User == user {
			return &t.Account.Subscriptions[i]
		}
	}
	return nil
}

// NameOf is the name of a subscription, as it is. The panel leaves it out for a grant without the
// subscribers' data: then the id stands for it.
func (t *Turn) NameOf(s *api.AccountSubscription) string {
	if s.Name == nil {
		return "#" + strconv.FormatInt(s.User, 10)
	}
	return *s.Name
}

// WithNotice is the HTML of a screen with the turn's notice on top.
func (t *Turn) WithNotice(html string) string {
	if t.Notice == "" {
		return html
	}
	return safe(t.Notice) + "\n\n" + html
}

// menuMessage is the chat's menu as the panel remembers it, 0 for none.
func (t *Turn) menuMessage() int64 {
	if t.Account.MenuMessageID == nil {
		return 0
	}
	return *t.Account.MenuMessageID
}
