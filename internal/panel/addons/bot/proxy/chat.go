package proxy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// scopeChats is the scope the chats granted to an installation are written to with.
const scopeChats = "bot:chats"

const fieldThread = "message_thread_id"

// Contacts are the accounts that wrote to the bot: *db.Queries.
type Contacts interface {
	GetTgChat(ctx context.Context, tgID int64) (db.TgChat, error)
	SetTgBlocked(ctx context.Context, arg db.SetTgBlockedParams) error
}

// ChatGrants knows the groups and channels the admin granted to installations (part 7.8а).
type ChatGrants interface {
	// Topics are the topics of chat granted to iid now, 0 for the whole chat; none: chat is not.
	Topics(ctx context.Context, iid string, chat int64) ([]int64, error)
	// Lost takes chat back from every installation that has it, as the bot cannot write there any more.
	Lost(ctx context.Context, chat int64, why Loss) error
}

// allowed checks what a call names against the database, in the order of bot_methods.yaml (checks): the
// chat, its topic, the messages and the files. The press an answerCallbackQuery is for is Telegram's to
// check: its id is random, and an add-on knows none but those of its updates.
func (h *Handler) allowed(ctx context.Context, p v3auth.Principal, call *Call) error {
	if err := h.chat(ctx, p, call); err != nil {
		return err
	}
	if err := h.messages(ctx, p.IID, call); err != nil {
		return err
	}
	if len(call.FileIDs) == 0 {
		return nil
	}
	own, err := h.d.Media.Known(ctx, call.FileIDs...)
	if err != nil {
		return fmt.Errorf("proxy: the panel's own pictures: %w", err)
	}
	if own {
		return Refuse(addonauth.CodeBotMethodDenied, call.Method+": a file_id is of a picture the panel sent")
	}
	return nil
}

// chat refuses a call to a chat that is not open to p. There is one word for all of them: which chat is
// the admin's is not told.
func (h *Handler) chat(ctx context.Context, p v3auth.Principal, call *Call) error {
	switch call.Kind {
	case rules.Contacts:
		open, err := h.contact(ctx, call.Chat)
		if err != nil || open {
			return err
		}
	case rules.Granted:
		topics, err := h.topics(ctx, p, call.Chat)
		if err != nil {
			return err
		}
		if len(topics) == 0 {
			break
		}
		if _, takes := call.method.Params[fieldThread]; takes && !slices.Contains(topics, 0) && !slices.Contains(topics, call.Thread) {
			return Refuse(addonauth.CodeChatDenied, "of this chat a topic is granted, and "+fieldThread+" must be its number")
		}
		return nil
	default:
		return nil // the method has no chat
	}
	return Refuse(addonauth.CodeChatDenied, "chat_id is neither a private chat of the bot nor a chat granted to the add-on")
}

// contact: the account wrote to the bot, and its chat is not one the panel keeps for itself.
func (h *Handler) contact(ctx context.Context, chat int64) (bool, error) {
	closed, err := h.d.Holder.Closed(ctx, chat)
	if err != nil {
		return false, fmt.Errorf("proxy: the panel's own chat: %w", err)
	}
	if closed {
		return false, nil
	}
	_, err = h.d.Contacts.GetTgChat(ctx, chat)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("proxy: the chat of a call: %w", err)
	}
	return true, nil
}

func (h *Handler) topics(ctx context.Context, p v3auth.Principal, chat int64) ([]int64, error) {
	if _, ok := p.Grant[scopeChats]; !ok || h.d.Grants == nil {
		return nil, nil
	}
	topics, err := h.d.Grants.Topics(ctx, p.IID, chat)
	if err != nil {
		return nil, fmt.Errorf("proxy: the chats granted to %s: %w", p.IID, err)
	}
	return topics, nil
}

// messages refuses a call that names a message iid may not: one the ledger does not have, or has from
// where the method does not take it.
func (h *Handler) messages(ctx context.Context, iid string, call *Call) error {
	if len(call.Messages) == 0 {
		return nil
	}
	named := make([]echo.Message, len(call.Messages))
	for i, m := range call.Messages {
		named[i] = echo.Message{Chat: call.Chat, ID: m.ID}
	}
	sources, err := h.d.Holder.Ledger().Sources(ctx, iid, named)
	if err != nil {
		return fmt.Errorf("proxy: the ledger of messages: %w", err)
	}
	for i, m := range call.Messages {
		if source, ok := sources[named[i]]; !ok || !slices.Contains(m.Sources, source) {
			return Refuse(addonauth.CodeBotMethodDenied, fmt.Sprintf("%s: the panel does not know the message %d as one the add-on may name here", call.Method, m.ID))
		}
	}
	return nil
}
