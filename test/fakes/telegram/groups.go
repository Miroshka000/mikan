package telegram

import (
	"slices"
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

// isCalled says whether asked, a chat_id, means the group: its number or any of its names.
func (g Group) isCalled(asked string) bool {
	named := func(name string) bool { return name != "" && strings.EqualFold("@"+name, asked) }
	return strconv.FormatInt(g.ID, 10) == asked || named(g.Username) || slices.ContainsFunc(g.Names, named)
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

// AddGroups puts the bot into groups and has the fake tell of them, by their number or any of their
// names, and of who is in them: getChat, getChatMember and getChatMemberCount.
func (s *Server) AddGroups(groups ...Group) {
	for _, g := range groups {
		s.AddChat(g.Chat)
	}
	of := func(answer func(g Group, call Call) (any, *Refusal)) func(Call) (any, *Refusal) {
		return func(call Call) (any, *Refusal) {
			i := slices.IndexFunc(groups, func(g Group) bool { return g.isCalled(call.Str("chat_id")) })
			if i < 0 {
				return nil, badRequest("chat not found")
			}
			return answer(groups[i], call)
		}
	}
	s.Answer("getChat", of(func(g Group, _ Call) (any, *Refusal) { return g.info(), nil }))
	s.Answer("getChatMember", of(func(g Group, call Call) (any, *Refusal) {
		if m, ok := g.Members[call.Int("user_id")]; ok {
			return m, nil
		}
		return nil, badRequest("user not found")
	}))
	s.Answer("getChatMemberCount", of(func(g Group, _ Call) (any, *Refusal) { return len(g.Members), nil }))
}
