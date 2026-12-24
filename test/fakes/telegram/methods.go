package telegram

import (
	"reflect"
	"strconv"
)

// methods are the methods the fake answers besides getMe and getUpdates (Server.answer). Each
// runs under the server's lock.
var methods = map[string]func(*Server, Call) (any, *Refusal){
	"sendMessage":            sendMessage,
	"sendPhoto":              sendFile("photo"),
	"sendDocument":           sendFile("document"),
	"sendMediaGroup":         sendMediaGroup,
	"sendChatAction":         sendChatAction,
	"editMessageText":        editText("text", maxText),
	"editMessageCaption":     editText("caption", maxCaption),
	"editMessageMedia":       editMedia,
	"editMessageReplyMarkup": editMarkup,
	"deleteMessage":          deleteMessage,
	"deleteMessages":         deleteMessages,
	"pinChatMessage":         pinChatMessage,
	"answerCallbackQuery":    answerCallbackQuery,
	"deleteWebhook":          done,
	"setMyCommands":          setMyCommands,
	"getMyCommands":          getMyCommands,
	"deleteMyCommands":       deleteMyCommands,
	"setChatMenuButton":      setChatMenuButton,
	"getChatMenuButton":      getChatMenuButton,
	"getChat":                getChat,
	"getChatMember":          getChatMember,
	"getChatMemberCount":     getChatMemberCount,
	"getFile":                getFile,
	"createInvoiceLink":      createInvoiceLink,
	"answerPreCheckoutQuery": answerPreCheckoutQuery,
	"refundStarPayment":      refundStarPayment,
}

func done(*Server, Call) (any, *Refusal) { return true, nil }

// maxCallbackData is what a button may carry, in bytes.
const maxCallbackData = 64

// markup is the inline keyboard of a call, nil without one or with another kind of keyboard:
// Telegram puts only an inline one on the message.
func markup(call Call) (any, *Refusal) {
	given, _ := call.Body["reply_markup"].(map[string]any)
	rows, ok := given["inline_keyboard"].([]any)
	if !ok {
		return nil, nil
	}
	shown := []any{}
	for _, row := range rows {
		buttons, _ := row.([]any)
		for _, b := range buttons {
			b, _ := b.(map[string]any)
			if refused := checkButton(b); refused != nil {
				return nil, refused
			}
		}
		if len(buttons) > 0 {
			shown = append(shown, row) // a row without buttons (the bot of 2.x sends a null one) is not on the message
		}
	}
	if len(shown) == 0 {
		return nil, nil
	}
	return map[string]any{"inline_keyboard": shown}, nil
}

// actions are what a button of an inline keyboard may do: exactly one of them.
var actions = []string{"callback_data", "url", "web_app", "login_url", "copy_text", "switch_inline_query", "switch_inline_query_current_chat", "pay"}

func checkButton(b map[string]any) *Refusal {
	n := 0
	for _, action := range actions {
		if _, ok := b[action]; ok {
			n++
		}
	}
	text, _ := b["text"].(string)
	data, _ := b["callback_data"].(string)
	switch {
	case text == "":
		return badRequest("field \"text\" of an inline keyboard button must be non-empty")
	case n != 1:
		return badRequest("text buttons are unallowed in the inline keyboard")
	case len(data) > maxCallbackData:
		return badRequest("BUTTON_DATA_INVALID")
	}
	return nil
}

// draft is the message a call sends, without its content: the chat, the topic, what it replies
// to and the keyboard.
func (s *Server) draft(call Call) (map[string]any, *Refusal) {
	id, refused := s.target(call)
	if refused != nil {
		return nil, refused
	}
	if refused := s.tooFast(id); refused != nil {
		return nil, refused
	}
	m := map[string]any{"from": s.cfg.Bot.bot(), "chat": s.chats[id].fields, "date": s.cfg.Now().Unix()}
	if thread := call.Int("message_thread_id"); thread != 0 {
		m["message_thread_id"] = thread
	}
	if refused := s.reply(call, id, m); refused != nil {
		return nil, refused
	}
	keyboard, refused := markup(call)
	if keyboard != nil {
		m["reply_markup"] = keyboard
	}
	return m, refused
}

// reply puts the message a call replies to into m, without what that one replies to itself.
func (s *Server) reply(call Call, chatID int64, m map[string]any) *Refusal {
	params, _ := call.Body["reply_parameters"].(map[string]any)
	if params == nil {
		params = map[string]any{"message_id": call.Body["reply_to_message_id"], "allow_sending_without_reply": call.Body["allow_sending_without_reply"]}
	}
	to := integer(params["message_id"])
	if to == 0 {
		return nil
	}
	if other := integer(params["chat_id"]); other != 0 {
		chatID = other
	}
	original := s.messages[messageKey{chatID, to}]
	if original == nil {
		if anyway, _ := params["allow_sending_without_reply"].(bool); anyway {
			return nil
		}
		return badRequest("message to be replied not found")
	}
	shown := clone(original.fields)
	delete(shown, "reply_to_message")
	m["reply_to_message"] = shown
	return nil
}

// post puts a message of the bot into its chat.
func (s *Server) post(m map[string]any) map[string]any {
	id := s.nextMessage()
	m["message_id"] = id
	s.spend(chatOf(m))
	s.messages[messageKey{chatOf(m), id}] = &message{fields: m, own: true, at: s.cfg.Now()}
	return m
}

// write puts text into m as Telegram shows it: param is text or caption.
func write(m, call map[string]any, param string, limit int) *Refusal {
	text, entities, refused := textOf(call, param, limit)
	if refused != nil {
		return refused
	}
	if param == "text" && text == "" {
		return badRequest("message text is empty")
	}
	name := "entities"
	if param == "caption" {
		name = "caption_entities"
	}
	delete(m, param)
	delete(m, name)
	if text != "" {
		m[param] = text
	}
	if len(entities) > 0 {
		m[name] = entities
	}
	return nil
}

func sendMessage(s *Server, call Call) (any, *Refusal) {
	m, refused := s.draft(call)
	if refused == nil {
		refused = write(m, call.Body, "text", maxText)
	}
	if refused != nil {
		return nil, refused
	}
	return s.post(m), nil
}

// sendFile is sendPhoto and sendDocument.
func sendFile(kind string) func(*Server, Call) (any, *Refusal) {
	return func(s *Server, call Call) (any, *Refusal) {
		m, refused := s.draft(call)
		if refused == nil {
			refused = write(m, call.Body, "caption", maxCaption)
		}
		if refused == nil {
			refused = s.attached(call, m, kind, call.Str(kind))
		}
		if refused != nil {
			return nil, refused
		}
		return s.post(m), nil
	}
}

func sendMediaGroup(s *Server, call Call) (any, *Refusal) {
	media, _ := call.Body["media"].([]any)
	if len(media) < 2 || len(media) > 10 {
		return nil, badRequest("an album has from 2 to 10 media")
	}
	var album []map[string]any
	for _, item := range media {
		item, _ := item.(map[string]any)
		m, refused := s.draft(call)
		if refused == nil {
			refused = s.mediaOf(call, item, m)
		}
		if refused != nil {
			return nil, refused
		}
		m["media_group_id"] = strconv.FormatInt(s.lastMessage+1, 10)
		album = append(album, m)
	}
	for _, m := range album {
		s.post(m)
	}
	return album, nil
}

// mediaOf puts an InputMedia of a call into m.
func (s *Server) mediaOf(call Call, item, m map[string]any) *Refusal {
	kind, _ := item["type"].(string)
	ref, _ := item["media"].(string)
	if refused := write(m, item, "caption", maxCaption); refused != nil {
		return refused
	}
	return s.attached(call, m, kind, ref)
}

func sendChatAction(s *Server, call Call) (any, *Refusal) {
	_, refused := s.target(call)
	return true, refused
}

// edit replaces a message of the bot's with what change makes of a copy of it.
func (s *Server) edit(call Call, change func(m map[string]any) *Refusal) (any, *Refusal) {
	id, refused := s.target(call)
	if refused != nil {
		return nil, refused
	}
	old := s.messages[messageKey{id, call.Int("message_id")}]
	switch {
	case old == nil:
		return nil, badRequest("message to edit not found")
	case !old.own:
		return nil, badRequest("message can't be edited")
	}
	m := clone(old.fields)
	keyboard, refused := markup(call)
	if refused != nil {
		return nil, refused
	}
	delete(m, "reply_markup")
	if keyboard != nil {
		m["reply_markup"] = keyboard
	}
	if refused := change(m); refused != nil {
		return nil, refused
	}
	if reflect.DeepEqual(m, old.fields) {
		return nil, badRequest("message is not modified: specified new message content and reply markup are exactly the same as a current content and reply markup of the message")
	}
	m["edit_date"] = s.cfg.Now().Unix()
	old.fields = m
	return m, nil
}

// editText is editMessageText and editMessageCaption.
func editText(param string, limit int) func(*Server, Call) (any, *Refusal) {
	return func(s *Server, call Call) (any, *Refusal) {
		return s.edit(call, func(m map[string]any) *Refusal {
			_, hasText := m["text"]
			if hasText != (param == "text") {
				return badRequest("there is no " + param + " in the message to edit")
			}
			return write(m, call.Body, param, limit)
		})
	}
}

func editMedia(s *Server, call Call) (any, *Refusal) {
	item, _ := call.Body["media"].(map[string]any)
	return s.edit(call, func(m map[string]any) *Refusal {
		delete(m, "photo")
		delete(m, "document")
		return s.mediaOf(call, item, m)
	})
}

func editMarkup(s *Server, call Call) (any, *Refusal) {
	return s.edit(call, func(map[string]any) *Refusal { return nil })
}

// remove deletes one message: the bot's own and, in a private chat, the person's.
func (s *Server) remove(chatID, id int64) *Refusal {
	key := messageKey{chatID, id}
	m := s.messages[key]
	switch {
	case m == nil:
		return badRequest("message to delete not found")
	case !m.own && chatID < 0, s.cfg.Now().Sub(m.at) > deletable:
		return badRequest("message can't be deleted")
	}
	delete(s.messages, key)
	return nil
}

func deleteMessage(s *Server, call Call) (any, *Refusal) {
	id, refused := s.target(call)
	if refused == nil {
		refused = s.remove(id, call.Int("message_id"))
	}
	return true, refused
}

// deleteMessages passes over the messages it cannot delete, as Telegram does.
func deleteMessages(s *Server, call Call) (any, *Refusal) {
	chatID, refused := s.target(call)
	if refused != nil {
		return nil, refused
	}
	ids, _ := call.Body["message_ids"].([]any)
	if len(ids) == 0 || len(ids) > 100 {
		return nil, badRequest("from 1 to 100 message identifiers are deleted at once")
	}
	for _, id := range ids {
		_ = s.remove(chatID, integer(id))
	}
	return true, nil
}

func pinChatMessage(s *Server, call Call) (any, *Refusal) {
	id, refused := s.target(call)
	if refused == nil && s.messages[messageKey{id, call.Int("message_id")}] == nil {
		refused = badRequest("message to pin not found")
	}
	return true, refused
}

func answerCallbackQuery(_ *Server, call Call) (any, *Refusal) {
	if call.Str("callback_query_id") == "" {
		return nil, badRequest("query is too old and response timeout expired or query ID is invalid")
	}
	return true, nil
}

func setMyCommands(s *Server, call Call) (any, *Refusal) {
	s.commands = call.Body["commands"]
	return true, nil
}

func getMyCommands(s *Server, _ Call) (any, *Refusal) {
	if s.commands == nil {
		return []any{}, nil
	}
	return s.commands, nil
}

func deleteMyCommands(s *Server, _ Call) (any, *Refusal) {
	s.commands = nil
	return true, nil
}

func setChatMenuButton(s *Server, call Call) (any, *Refusal) {
	s.menu = call.Body["menu_button"]
	return true, nil
}

func getChatMenuButton(s *Server, _ Call) (any, *Refusal) {
	if s.menu == nil {
		return map[string]any{"type": "commands"}, nil
	}
	return s.menu, nil
}
