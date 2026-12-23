package chats

import (
	"context"
	"errors"
	"strconv"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

const (
	// refreshEvery is how often Telegram is asked what the granted chats are called now.
	refreshEvery = 5 * time.Minute
	// refreshTimeout bounds what is asked of one chat.
	refreshTimeout = 10 * time.Second
)

// Run keeps the titles and the public names of the granted chats as Telegram has them, until ctx ends.
// The links of the holder may be to a granted chat by its name, which another chat may take once this
// one has dropped it; and a chat that became public makes the grant more dangerous (К7).
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.refresh(ctx); err != nil && ctx.Err() == nil {
				s.d.Log.Warn("addons: the names of the granted chats not refreshed", "err", err)
			}
		}
	}
}

// refresh asks Telegram of each chat granted to an installation, the admin's few, and writes down what
// changed. A chat Telegram does not tell of stays as it was: a post there says why (Lost).
func (s *Service) refresh(ctx context.Context) error {
	granted, err := s.chats.Open(ctx)
	if err != nil || len(granted) == 0 {
		return err
	}
	tg, _, err := s.d.Telegram()
	if errors.Is(err, tgate.ErrOff) {
		return nil
	}
	if err != nil {
		return err
	}
	var failed error
	for chat, known := range granted {
		info, err := chatNow(ctx, tg, chat)
		if refused(err) {
			continue
		}
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		title, username := info.Title, publicNameOf(info)
		for _, k := range known {
			if k.Title == title && k.Username == username {
				continue
			}
			failed = errors.Join(failed, s.rename(ctx, k.IID, chat, title, username))
		}
	}
	return failed
}

func chatNow(ctx context.Context, tg *tgapi.Client, chat int64) (tgapi.ChatInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	return tg.GetChat(ctx, strconv.FormatInt(chat, 10))
}

func (s *Service) rename(ctx context.Context, iid string, chat int64, title, username string) error {
	var published bool
	err := s.d.Store.Tx(ctx, func(q *db.Queries) (err error) {
		published, err = s.d.Grants.RenameChat(ctx, q, iid, chat, title, username)
		return err
	})
	if errors.Is(err, v3auth.ErrNotFound) { // removed meanwhile, its chats with it
		return nil
	}
	if err == nil && published {
		s.d.Changed()
	}
	return err
}

// publicNameOf is the name a chat is known by to everybody, without "@", "" for a private one.
func publicNameOf(info tgapi.ChatInfo) string {
	if info.Username == "" && len(info.ActiveUsernames) > 0 {
		return info.ActiveUsernames[0]
	}
	return info.Username
}
