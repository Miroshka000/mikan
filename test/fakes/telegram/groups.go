package telegram

import (
	"strconv"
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

// AddGroups puts the bot into groups and has the fake tell of them, by their number or any of their
// names, and of who is in them: getChat, getChatMember and getChatMemberCount.
func (s *Server) AddGroups(groups ...Group) {
	for _, g := range groups {
		s.AddChat(g.Chat)
	}
	find := func(call Call) (Group, *Refusal) {
		asked := call.Str("chat_id")
		for _, g := range groups {
			for _, name := range append([]string{g.Username}, g.Names...) {
				if name != "" && strings.EqualFold("@"+name, asked) {
					return g, nil
				}
			}
			if strconv.FormatInt(g.ID, 10) == asked {
				return g, nil
			}
		}
		return Group{}, badRequest("chat not found")
	}
	s.Answer("getChat", func(call Call) (any, *Refusal) {
		g, refused := find(call)
		if refused != nil {
			return nil, refused
		}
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
		return info, nil
	})
	s.Answer("getChatMember", func(call Call) (any, *Refusal) {
		g, refused := find(call)
		if refused != nil {
			return nil, refused
		}
		if m, ok := g.Members[call.Int("user_id")]; ok {
			return m, nil
		}
		return nil, badRequest("user not found")
	})
	s.Answer("getChatMemberCount", func(call Call) (any, *Refusal) {
		g, refused := find(call)
		if refused != nil {
			return nil, refused
		}
		return len(g.Members), nil
	})
}
