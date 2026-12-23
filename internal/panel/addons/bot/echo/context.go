package echo

import (
	"context"
	"fmt"
)

// Message is a message by its chat and number.
type Message struct{ Chat, ID int64 }

// Ledger knows the messages of an installation: its own and those it got in updates (part 7.5a
// keeps them).
type Ledger interface {
	// Known tells which of messages the installation iid has seen: those are true in the answer.
	// It is asked once for an answer or a batch of updates.
	Known(ctx context.Context, iid string, messages []Message) (map[Message]bool, error)
}

// The fields of a message that repeat another one (bot_methods.yaml, redaction.reply_context),
// and the one of a message about a pinned message.
const (
	fieldReply    = "reply_to_message"
	fieldExternal = "external_reply"
	fieldQuote    = "quote"
	fieldPinned   = "pinned_message"
)

// dropForeign takes out the quoted messages the ledger does not know.
func (r *Redactor) dropForeign(ctx context.Context, iid string, docs []*node) error {
	var quoted []Message
	for _, doc := range docs {
		quoted = appendQuoted(quoted, doc)
	}
	seen := map[Message]bool{}
	if len(quoted) > 0 {
		var err error
		if seen, err = r.d.Ledger.Known(ctx, iid, quoted); err != nil {
			return fmt.Errorf("echo: read the ledger of messages: %w", err)
		}
	}
	for _, doc := range docs {
		dropUnseen(doc, seen)
	}
	return nil
}

func appendQuoted(to []Message, n *node) []Message {
	for i, item := range n.items {
		if n.kind == object {
			switch n.names[i].str {
			case fieldReply, fieldExternal, fieldPinned:
				if m, ok := messageOf(item); ok {
					to = append(to, m)
				}
			}
		}
		to = appendQuoted(to, item)
	}
	return to
}

// messageOf is the message a quoted one is; ok is false when Telegram does not say, as of one in
// a private chat quoted in another chat.
func messageOf(n *node) (m Message, ok bool) {
	var okChat, okID bool
	m.Chat, okChat = n.get("chat").get("id").integer()
	m.ID, okID = n.get("message_id").integer()
	return m, okChat && okID
}

func dropUnseen(n *node, seen map[Message]bool) {
	known := func(quoted *node) bool {
		m, ok := messageOf(quoted)
		return ok && seen[m]
	}
	if n.kind == object {
		// The quote is of the message replied to: it goes with it.
		reply, external := known(n.get(fieldReply)), known(n.get(fieldExternal))
		n.remove(func(name string) bool {
			return name == fieldReply && !reply || name == fieldExternal && !external || name == fieldQuote && !reply && !external
		})
		for i, name := range n.names {
			if name.str == fieldPinned && !known(n.items[i]) {
				n.items[i] = inaccessible(n.items[i])
			}
		}
	}
	for _, item := range n.items {
		dropUnseen(item, seen)
	}
}

// inaccessible is Telegram's InaccessibleMessage: the chat and the number of a message there is
// nothing else to tell of, its date 0.
func inaccessible(message *node) *node {
	out := &node{kind: object, changed: true}
	for _, field := range []string{"chat", "message_id"} {
		if v := message.get(field); v != nil {
			out.add(field, v)
		}
	}
	out.add("date", newInteger(0))
	return out
}
