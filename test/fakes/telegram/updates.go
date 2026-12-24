package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Person is a Telegram account.
type Person struct {
	ID        int64
	FirstName string
	Username  string
	Lang      string // the language of their Telegram, "" for none known
}

func (p Person) user() map[string]any {
	u := map[string]any{"id": p.ID, "is_bot": false, "first_name": p.FirstName}
	if p.Username != "" {
		u["username"] = p.Username
	}
	if p.Lang != "" {
		u["language_code"] = p.Lang
	}
	return u
}

func (p Person) bot() map[string]any {
	u := p.user()
	u["is_bot"] = true
	return u
}

// ofBots is what getMe alone says of a bot. aiogram takes no answer without all of it.
var ofBots = [...]string{
	"can_join_groups", "can_read_all_group_messages", "supports_guest_queries", "supports_inline_queries",
	"needs_inline_query_location", "can_connect_to_business", "has_main_web_app", "has_topics_enabled",
	"allows_users_to_create_topics", "has_topic_sidebar", "can_manage_bots", "supports_join_request_queries",
}

// me is the bot as getMe tells it of itself.
func (p Person) me() map[string]any {
	u := p.bot()
	for _, field := range ofBots {
		u[field] = field == "can_join_groups"
	}
	return u
}

// update is an update as getUpdates hands it out.
type update struct {
	id  int64
	raw json.RawMessage
}

// Sent is what a person did as it reached the bot: the update that tells of it, whole as
// getUpdates has it, and the message it is about, 0 without one.
type Sent struct {
	Update  int64
	Message int64
	Raw     json.RawMessage
}

var (
	// ErrNoMessage: the button pressed is on no message of the chat (never sent, or deleted).
	ErrNoMessage = errors.New("no such message in the chat")
	// ErrNoInvoice: the bot made no invoice with this link.
	ErrNoInvoice = errors.New("no such invoice")
	// ErrNoCharge: nobody paid with this charge, or its money is back already.
	ErrNoCharge = errors.New("no such payment")
)

// Push queues an update as a test writes it: anything that is a JSON object of one, a
// tgapi.Update included. Its update_id is given here; so are, to its message, an id and a date
// it does not have, and to a pressed button's message what the fake knows of it. The fields
// that are null are left out, as Telegram leaves them.
func (s *Server) Push(up any) (Sent, error) {
	raw, err := json.Marshal(up)
	if err != nil {
		return Sent{}, err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Sent{}, fmt.Errorf("an update is a JSON object: %w", err)
	}
	dropNulls(fields)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.push(fields), nil
}

// dropNulls takes the fields that are null out of v, at any depth.
func dropNulls(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if e == nil {
				delete(v, k)
				continue
			}
			dropNulls(e)
		}
	case []any:
		for _, e := range v {
			dropNulls(e)
		}
	}
}

// push queues an update under the lock.
func (s *Server) push(fields map[string]any) Sent {
	s.lastUpdate++
	sent := Sent{Update: s.lastUpdate}
	fields["update_id"] = s.lastUpdate
	if m, ok := fields["message"].(map[string]any); ok {
		sent.Message = s.receive(m)
	}
	if q, ok := fields["callback_query"].(map[string]any); ok {
		if m, ok := q["message"].(map[string]any); ok {
			key := messageKey{chatOf(m), integerOf(m["message_id"])}
			if known := s.messages[key]; known != nil {
				q["message"] = known.fields
			}
			sent.Message = key.id
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		panic("telegram fake: an update of JSON values does not encode: " + err.Error())
	}
	sent.Raw = raw
	s.updates = append(s.updates, update{id: s.lastUpdate, raw: raw})
	s.wake()
	return sent
}

// receive keeps a message a person sent: the bot may delete it and reply to it.
func (s *Server) receive(m map[string]any) int64 {
	id := integerOf(m["message_id"])
	if id == 0 {
		id = s.nextMessage()
		m["message_id"] = id
	}
	s.lastMessage = max(s.lastMessage, id)
	if _, dated := m["date"]; !dated {
		m["date"] = s.cfg.Now().Unix()
	}
	c, _ := m["chat"].(map[string]any)
	chatID := integerOf(c["id"])
	from, _ := m["from"].(map[string]any)
	s.meet(chatID, from)
	s.messages[messageKey{chatID, id}] = &message{fields: m, at: time.Unix(integerOf(m["date"]), 0)}
	return id
}

// Say is a person writing to the bot.
func (s *Server) Say(from Person, text string) Sent {
	m := map[string]any{"text": text}
	if strings.HasPrefix(text, "/") {
		command, _, _ := strings.Cut(text, " ")
		m["entities"] = []any{map[string]any{"type": "bot_command", "offset": 0, "length": utf16Len(command)}}
	}
	return s.write(from, m)
}

// SendPicture is a person sending the bot a photo with a caption under it, "" for none.
func (s *Server) SendPicture(from Person, data []byte, caption string) Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]any{"photo": s.photo(s.keep(Upload{Name: "photo.jpg", ContentType: "image/jpeg", Data: data}, "photos"))}
	if caption != "" {
		m["caption"] = caption
	}
	return s.writeLocked(from, m)
}

func (s *Server) write(from Person, m map[string]any) Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(from, m)
}

func (s *Server) writeLocked(from Person, m map[string]any) Sent {
	m["from"], m["chat"] = from.user(), s.privateChat(from)
	return s.push(map[string]any{"message": m})
}

// privateChat is the chat of a person with the bot, which there is from now on.
func (s *Server) privateChat(p Person) map[string]any {
	s.meet(p.ID, p.user())
	return s.chats[p.ID].fields
}

// Press is a person pressing the button with data under a message of their chat with the bot.
// The data need not be on the message now: an edit may have taken its button away just before.
func (s *Server) Press(from Person, messageID int64, data string) (Sent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.messages[messageKey{from.ID, messageID}]
	if m == nil || !m.own {
		return Sent{}, ErrNoMessage
	}
	return s.push(map[string]any{"callback_query": map[string]any{"id": "press-" + strconv.FormatInt(s.lastUpdate+1, 10), "from": from.user(),
		"message": m.fields, "chat_instance": strconv.FormatInt(from.ID, 10), "data": data}}), nil
}

// poll is getUpdates: what no offset has confirmed, or nothing once the wait is over.
func (s *Server) poll(ctx context.Context, call Call) (any, *Refusal) {
	if refused := s.asked(call.Method); refused != nil {
		return nil, refused
	}
	offset, limit := call.Int("offset"), call.Int("limit")
	if limit <= 0 {
		limit = 100
	}
	s.mu.Lock()
	s.offsets = append(s.offsets, offset)
	s.updates = after(s.updates, offset)
	s.wake()
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, min(s.cfg.PollWait, time.Duration(call.Int("timeout"))*time.Second))
	defer cancel()
	for {
		s.mu.Lock()
		got := s.updates[:min(int(limit), len(s.updates))]
		out := make([]json.RawMessage, len(got))
		for i, u := range got {
			out[i] = u.raw
		}
		changed := s.changed
		s.mu.Unlock()
		if len(out) > 0 {
			return out, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return out, nil
		}
	}
}

// after are the updates from offset on: the ones before it are confirmed.
func after(updates []update, offset int64) []update {
	var left []update
	for _, u := range updates {
		if u.id >= offset {
			left = append(left, u)
		}
	}
	return left
}
