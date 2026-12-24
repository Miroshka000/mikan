package telegram

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// deletable is how long a message may be deleted by a bot.
const deletable = 48 * time.Hour

// Chat is a group, a supergroup or a channel the bot is in.
type Chat struct {
	ID       int64
	Kind     string // group, supergroup or channel
	Title    string
	Username string // its public name, "" for none
}

// chat is a chat as the fake keeps it.
type chat struct {
	fields  map[string]any
	group   *Group // nil of a private chat, and of a group nobody told the fake of
	blocked bool
	moved   int64 // the supergroup it became
}

// messageKey: a message's id is its chat's.
type messageKey struct{ chat, id int64 }

// message is a message of a chat: the JSON Telegram shows it as.
type message struct {
	fields map[string]any
	own    bool // the bot sent it
	at     time.Time
}

// AddChat puts the bot into a group or a channel.
func (s *Server) AddChat(c Chat) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addGroup(Group{Chat: c})
}

func (s *Server) addGroup(g Group) {
	fields := map[string]any{"id": g.ID, "type": g.Kind, "title": g.Title}
	if g.Username != "" {
		fields["username"] = g.Username
	}
	s.chats[g.ID] = &chat{fields: fields, group: &g}
}

// Block makes a person block the bot; Unblock takes it back.
func (s *Server) Block(chatID int64) { s.setBlocked(chatID, true) }

// Unblock ends Block.
func (s *Server) Unblock(chatID int64) { s.setBlocked(chatID, false) }

func (s *Server) setBlocked(chatID int64, blocked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meet(chatID, nil)
	s.chats[chatID].blocked = blocked
}

// Migrate turns a group into the supergroup to: whoever writes to the group is told where it is,
// and the bot gets the service message Telegram sends in each of the two.
func (s *Server) Migrate(from, to int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meet(from, nil)
	old := s.chats[from]
	title, _ := old.fields["title"].(string)
	s.addGroup(Group{Chat: Chat{ID: to, Kind: "supergroup", Title: title}})
	old.moved = to
	s.push(map[string]any{"message": map[string]any{"chat": old.fields, "migrate_to_chat_id": to}})
	s.push(map[string]any{"message": map[string]any{"chat": s.chats[to].fields, "migrate_from_chat_id": from}})
}

// Messages are the messages of a chat as Telegram shows them now, the oldest first: edited,
// without the deleted ones. The maps are the fake's own: read them, do not change them.
func (s *Server) Messages(chatID int64) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for key, m := range s.messages {
		if key.chat == chatID {
			out = append(out, m.fields)
		}
	}
	slices.SortFunc(out, func(a, b map[string]any) int {
		return cmp.Compare(integerOf(a["message_id"]), integerOf(b["message_id"]))
	})
	return out
}

// Menu is the menu button as setChatMenuButton left it, nil: never set. SetMenu sets it past
// the bot, as BotFather does.
func (s *Server) Menu() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.menu
}

// SetMenu puts a menu button there, nil for none.
func (s *Server) SetMenu(button any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.menu = button
}

// meet makes a chat known, by the account that wrote in it when there is one. A private chat's
// id is its account's.
func (s *Server) meet(id int64, from map[string]any) {
	c := s.chats[id]
	if c == nil {
		kind := "private"
		switch {
		case id < -1_000_000_000_000:
			kind = "supergroup"
		case id < 0:
			kind = "group"
		}
		c = &chat{fields: map[string]any{"id": id, "type": kind}}
		s.chats[id] = c
	}
	if id <= 0 || from == nil {
		return
	}
	fields := map[string]any{"id": id, "type": "private"}
	for _, name := range []string{"first_name", "username"} {
		if v, ok := from[name]; ok {
			fields[name] = v
		}
	}
	c.fields = fields
}

// asks is the chat a call names by its id or any of its public names, nil when the fake knows none.
func (s *Server) asks(call Call) *chat {
	if c := s.chats[call.Int("chat_id")]; c != nil {
		return c
	}
	name, ok := strings.CutPrefix(call.Str("chat_id"), "@")
	if !ok {
		return nil
	}
	for _, c := range s.chats {
		if c.group != nil && c.group.isCalled(name) {
			return c
		}
	}
	return nil
}

// target is the chat a call names by its id or @username, nil and the refusal when the bot
// cannot write to it now.
func (s *Server) target(call Call) (int64, *Refusal) {
	id := call.Int("chat_id")
	if c := s.asks(call); c != nil {
		id = integerOf(c.fields["id"])
	}
	if id == 0 {
		return 0, badRequest("chat not found")
	}
	s.meet(id, nil)
	switch c := s.chats[id]; {
	case c.moved != 0:
		refused := badRequest("group chat was upgraded to a supergroup chat")
		refused.MigrateTo = c.moved
		return 0, refused
	case c.blocked:
		refused := Blocked
		return 0, &refused
	}
	return id, nil
}

func (s *Server) nextMessage() int64 {
	s.lastMessage++
	return s.lastMessage
}

func chatOf(m map[string]any) int64 {
	c, _ := m["chat"].(map[string]any)
	return integerOf(c["id"])
}

// integerOf is integer for the fake's own values too, which are not read from JSON.
func integerOf(v any) int64 {
	if n, ok := v.(int64); ok {
		return n
	}
	return integer(v)
}
