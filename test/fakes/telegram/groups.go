package telegram

import (
	"net/http"
	"slices"
	"strings"
)

// Group is a group, a supergroup or a channel with who is in it.
type Group struct {
	Chat
	Names []string // its other public names
	Forum bool
	// Muted: a member without a role may not write.
	Muted bool
	// Members are the answers of getChatMember by the account: its status, and the rights that matter.
	Members map[int64]map[string]any
}

// isCalled says whether the group has the public name.
func (g Group) isCalled(name string) bool {
	named := func(own string) bool { return own != "" && strings.EqualFold(own, name) }
	return named(g.Username) || slices.ContainsFunc(g.Names, named)
}

// info is the answer of getChat.
func (g Group) info() map[string]any {
	info := map[string]any{"id": g.ID, "type": g.Kind, "title": g.Title}
	if g.Username != "" {
		info["username"], info["active_usernames"] = g.Username, append([]string{g.Username}, g.Names...)
	}
	if g.Forum {
		info["is_forum"] = true
	}
	if g.Kind != "channel" {
		info["permissions"] = map[string]any{"can_send_messages": !g.Muted}
	}
	return info
}

// AddGroups puts the bot into groups, and has getChat, getChatMember and getChatMemberCount tell of
// them. A group with no word of the bot in Members has it as an administrator.
func (s *Server) AddGroups(groups ...Group) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range groups {
		s.addGroup(g)
	}
}

func getChat(s *Server, call Call) (any, *Refusal) {
	c := s.asks(call)
	switch {
	case c == nil:
		return nil, badRequest("chat not found")
	case c.group != nil:
		return c.group.info(), nil
	}
	return c.fields, nil
}

// getChatMember answers by what the bot is in the chat: an administrator learns of anyone, a member
// of a group too, but not one of a channel, and a bot that is not there learns nothing.
func getChatMember(s *Server, call Call) (any, *Refusal) {
	c := s.asks(call)
	if c == nil || c.group == nil {
		return nil, badRequest("chat not found")
	}
	g, user := c.group, call.Int("user_id")
	bot, told := g.Members[s.cfg.Bot.ID]
	if !told {
		bot = map[string]any{"status": "administrator"}
	}
	switch status := bot["status"]; {
	case status == "left":
		return nil, &Refusal{Code: http.StatusForbidden, Description: "Forbidden: bot is not a member of the " + g.Kind + " chat"}
	case status == "kicked":
		return nil, &Refusal{Code: http.StatusForbidden, Description: "Forbidden: bot was kicked from the " + g.Kind + " chat"}
	case g.Kind == "channel" && status != "administrator":
		return nil, badRequest("member list is inaccessible")
	case user == s.cfg.Bot.ID:
		return bot, nil
	}
	if m, ok := g.Members[user]; ok {
		return m, nil
	}
	if s.chats[user] != nil { // an account Telegram showed the bot
		return map[string]any{"status": "left"}, nil
	}
	return nil, badRequest("user not found")
}

func getChatMemberCount(s *Server, call Call) (any, *Refusal) {
	c := s.asks(call)
	if c == nil || c.group == nil {
		return nil, badRequest("chat not found")
	}
	return len(c.group.Members), nil
}
