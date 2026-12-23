package chats

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	// nameHolds is how long the number of a chat by its @name is good for: a name may go to another chat.
	nameHolds = time.Minute
	// namesTimeout bounds what the names of the panel's own chats cost a call that waits for them.
	namesTimeout = 5 * time.Second
	// namesMax bounds the names kept: the settings have a few at a time.
	namesMax = 64
)

// names are the numbers of the chats the settings call by @name, as Telegram told them last. The zero
// value is ready to use.
type names struct {
	mu   sync.Mutex
	told map[string]namedChat // by the name in small letters
}

// namedChat is the chat of a name: the number 0 for a name Telegram knows no chat by.
type namedChat struct {
	id int64
	at time.Time
}

func (n *names) last(name string) (namedChat, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	chat, ok := n.told[strings.ToLower(name)]
	return chat, ok
}

func (n *names) keep(name string, chat namedChat) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.told == nil || len(n.told) >= namesMax {
		n.told = map[string]namedChat{}
	}
	n.told[strings.ToLower(name)] = chat
}

// numbered is taken with the numbers of the chats the settings call by @name: a chat may have several
// public names, and one it got after it was granted. The error is what Telegram did not tell, and of
// tgate.ErrOff that nobody asked it: such a chat is left to be known by its name alone.
func (s *Service) numbered(ctx context.Context, taken ownChats) (ownChats, error) {
	ctx, cancel := context.WithTimeout(ctx, namesTimeout)
	defer cancel()
	var failed error
	for i, own := range taken {
		if !strings.HasPrefix(own.chat, "@") {
			continue
		}
		id, err := s.numberOfName(ctx, own.chat)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		taken[i].id = id
	}
	return taken, failed
}

// numberOfName is the number of the chat called name, 0 for one Telegram does not know. While Telegram
// does not answer it is the last one told.
func (s *Service) numberOfName(ctx context.Context, name string) (int64, error) {
	last, known := s.names.last(name)
	now := s.d.Now()
	if known && now.Sub(last.at) < nameHolds {
		return last.id, nil
	}
	id, err := s.askNumber(ctx, name)
	switch {
	case err == nil:
		s.names.keep(name, namedChat{id: id, at: now})
		return id, nil
	case known:
		return last.id, nil
	}
	return 0, err
}

func (s *Service) askNumber(ctx context.Context, name string) (int64, error) {
	tg, _, err := s.d.Telegram()
	if err != nil {
		return 0, err
	}
	info, err := tg.GetChat(ctx, name)
	if err != nil && !refused(err) {
		return 0, fmt.Errorf("chats: the panel's own chat: %w", err)
	}
	return info.ID, nil
}
