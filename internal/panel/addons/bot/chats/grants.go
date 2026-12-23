package chats

import (
	"context"
	"errors"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/proxy"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgapi"
)

// Deps are what a Service works with.
type Deps struct {
	Store  *store.Store
	Grants *v3store.Grants
	// Settings are read at every call of the proxy to a group: a short cache does.
	Settings *settings.Settings
	// Telegram is the service's bot that runs with its account's id, or tgate.ErrOff.
	Telegram func() (client *tgapi.Client, bot int64, err error)
	// Changed is told after the chats of an installation changed, for the addon to hear of it.
	Changed func()
}

// Service grants chats and says which are granted.
type Service struct {
	d     Deps
	chats *v3store.Chats
}

var (
	_ proxy.ChatGrants = (*Service)(nil)
	_ links.ChatNames  = (*Service)(nil)
)

func New(d Deps) *Service { return &Service{d: d, chats: v3store.NewChats(d.Store.Q)} }

// Grant grants iid a chat Check gave, by the admin by who saw it beside the grant of baseRev
// (v3store.Grants.GrantChat).
func (s *Service) Grant(ctx context.Context, iid string, baseRev int64, chat v3store.ChatGrant, by int64) error {
	return s.change(ctx, func(q *db.Queries) error { return s.d.Grants.GrantChat(ctx, q, iid, baseRev, chat, by) })
}

// Revoke takes a chat, or its topic thread, back from iid: it is closed from the addon's next call.
func (s *Service) Revoke(ctx context.Context, iid string, chat, thread, by int64) error {
	return s.change(ctx, func(q *db.Queries) error { return s.d.Grants.RevokeChat(ctx, q, iid, chat, thread, by) })
}

func (s *Service) change(ctx context.Context, do func(q *db.Queries) error) error {
	if err := s.d.Store.Tx(ctx, do); err != nil {
		return err
	}
	s.d.Changed()
	return nil
}

// List are the chats of iid, the latest first. One that is closed has its Reason: what the panel took
// it back for, or ClosedChat for one it uses itself by now.
func (s *Service) List(ctx context.Context, iid string) ([]v3store.ChatGrant, error) {
	chats, err := s.chats.Of(ctx, iid)
	if err != nil || len(chats) == 0 {
		return nil, err
	}
	taken, err := s.own(ctx)
	if err != nil {
		return nil, err
	}
	for i, chat := range chats {
		if chat.Open() && taken.has(chat.ID, chat.Thread, chat.Username) {
			chats[i].Reason = string(ClosedChat)
		}
	}
	return chats, nil
}

// Open are the chats iid may post to now, the latest first.
func (s *Service) Open(ctx context.Context, iid string) ([]v3store.ChatGrant, error) {
	chats, err := s.List(ctx, iid)
	open := make([]v3store.ChatGrant, 0, len(chats))
	for _, chat := range chats {
		if chat.Reason == "" {
			open = append(open, chat)
		}
	}
	return open, err
}

// Topics implements proxy.ChatGrants.
func (s *Service) Topics(ctx context.Context, iid string, chat int64) ([]int64, error) {
	open, err := s.Open(ctx, iid)
	var topics []int64
	for _, c := range open {
		if c.ID == chat {
			topics = append(topics, c.Thread)
		}
	}
	return topics, err
}

// PublicNames implements links.ChatNames.
func (s *Service) PublicNames(ctx context.Context, iid string) ([]string, error) {
	open, err := s.Open(ctx, iid)
	var names []string
	for _, c := range open {
		if c.Username != "" {
			names = append(names, c.Username)
		}
	}
	return names, err
}

// Lost implements proxy.ChatGrants. The installations are few: the bot has one holder.
func (s *Service) Lost(ctx context.Context, chat int64, why proxy.Loss) error {
	iids, err := s.chats.GrantedTo(ctx, chat)
	if err != nil {
		return err
	}
	for _, iid := range iids {
		err := s.change(ctx, func(q *db.Queries) error { return s.d.Grants.LoseChat(ctx, q, iid, chat, string(why)) })
		if err != nil && !errors.Is(err, v3auth.ErrNotFound) { // removed meanwhile, its chats with it
			return err
		}
	}
	return nil
}
