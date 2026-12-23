package proxy

import (
	"context"
	"net/http"
	"strings"

	"mikan/internal/panel/store/db"
)

// Loss is why the bot cannot write to a granted chat any more.
type Loss string

const (
	LossMigrated   Loss = "migrated"        // the group became a supergroup with another number
	LossNotMember  Loss = "bot_not_member"  // the bot was put out of the chat
	LossCannotPost Loss = "bot_cannot_post" // the bot has no right to write there
)

// Blocks acts on what a refusal of Telegram's says of a chat for good (§8.2). A subscriber who blocked
// the bot gets nothing more from the panel until he writes again; a granted chat the bot cannot write
// to is taken back, and the admin sees why: the panel goes on to no new number of a chat by itself.
type Blocks struct {
	Contacts Contacts
	Grants   ChatGrants // nil while the panel grants no chats
}

// Refused takes in that Telegram refused a call to chat with status and description; migrateTo is the
// number the chat has now, 0 when Telegram names none. Whatever the words of a 403 are, the bot does
// not reach that subscriber: the outbox takes it so for the panel's own messages.
func (b Blocks) Refused(ctx context.Context, chat int64, status int, description string, migrateTo int64) error {
	switch {
	case chat > 0 && status == http.StatusForbidden:
		return b.Contacts.SetTgBlocked(ctx, db.SetTgBlockedParams{Blocked: 1, TgID: chat})
	case chat < 0 && b.Grants != nil:
		if why := lossOf(description, migrateTo); why != "" {
			return b.Grants.Lost(ctx, chat, why)
		}
	}
	return nil
}

// lossOf is what the words of a refusal mean for a group or a channel, "" for nothing that lasts. A
// right the bot lacks for one kind of messages, as photos or polls, or for an act such as a pin leaves
// it the texts, which is what a chat is granted for (chats.Check).
func lossOf(description string, migrateTo int64) Loss {
	words := strings.ToLower(description)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(words, part) {
				return true
			}
		}
		return false
	}
	switch {
	case migrateTo != 0:
		return LossMigrated
	case has("kicked", "not a member"):
		return LossNotMember
	case has("not enough rights to send text messages", "have no rights to send a message", "need administrator rights", "chat_write_forbidden"):
		return LossCannotPost
	}
	return ""
}
