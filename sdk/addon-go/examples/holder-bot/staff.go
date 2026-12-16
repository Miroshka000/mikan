package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
)

const botChatsPath = "/api/v1/bot/chats"

// staffChat is a chat or channel the admin granted to this installation on the
// addon page (bot:chats, the addons-v3/bot docs). Field names are a draft until the API reference.
type staffChat struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	ThreadID int64  `json:"thread_id"` // forum topic; the proxy requires it when set
}

type staffChatsReply struct {
	Items []staffChat `json:"items"`
}

// staffChats caches the granted list. It changes only by the admin's hand and
// is reloaded on grant.changed, so there is no need to ask before every post.
type staffChats struct {
	mu    sync.RWMutex
	items []staffChat
}

func (s *staffChats) reload(ctx context.Context, panel *panelClient) error {
	var reply staffChatsReply
	if err := panel.do(ctx, panelRequest{method: http.MethodGet, path: botChatsPath}, &reply); err != nil {
		return fmt.Errorf("granted chats: %w", err)
	}
	s.mu.Lock()
	s.items = reply.Items
	s.mu.Unlock()
	return nil
}

func (s *staffChats) list() []staffChat {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]staffChat(nil), s.items...)
}

// postToStaff publishes text to every granted chat. The text must not carry
// subscriber placeholders: many people read such a chat, and the proxy answers
// 403 placeholder_denied (the addons-v3/bot docs).
func (b *bot) postToStaff(ctx context.Context, text string) error {
	if !b.settings.get().staffPosts() {
		return nil
	}
	for _, chat := range b.chats.list() {
		if err := b.tg.send(ctx, outgoing{ChatID: chat.ID, ThreadID: chat.ThreadID, Text: text}); err != nil {
			return fmt.Errorf("staff chat %d: %w", chat.ID, err)
		}
	}
	return nil
}
