package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/rules"
)

// noteTime bounds the noting of what a call came to, which the end of the request does not stop.
const noteTime = 10 * time.Second

// telegramAnswer is an answer of the Bot API in the fields the panel goes by.
type telegramAnswer struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	Parameters  struct {
		MigrateTo int64 `json:"migrate_to_chat_id"`
	} `json:"parameters"`
}

// answered notes what came of a call and gives Telegram's answer as the addon may see it. pictures are
// the notes of sending.
func (h *Handler) answered(ctx context.Context, iid string, out *Outgoing, pictures []int64, got reply) (answer, error) {
	var a telegramAnswer
	if err := json.Unmarshal(got.body, &a); err != nil {
		h.d.Log.Warn("telegram: the answer to a call of the bot's holder cannot be read", "method", out.Method, "status", got.status)
		return answer{}, noAnswer()
	}
	if got.status == http.StatusUnauthorized {
		// It is the token of the panel's own that Telegram does not take: the addon's is good.
		return answer{}, botOff()
	}
	if !a.OK {
		if err := h.blocks.Refused(ctx, out.Chat, got.status, a.Description, a.Parameters.MigrateTo); err != nil {
			h.d.Log.Warn("addons v3: a chat the bot cannot write to is not marked", "err", err)
		}
	} else if err := h.sent(ctx, iid, out, pictures, a.Result); err != nil {
		return answer{}, err
	}
	body, err := h.d.Redactor.Answer(ctx, iid, out.Known, got.body)
	if errors.Is(err, echo.ErrUnreadable) {
		return answer{}, noAnswer()
	}
	return answer{status: got.status, body: body}, err
}

// sent notes the messages of result, Telegram's answer to a call that did what it asked: those the
// installation made become its own, and the pictures the panel drew are known from then on. Without the
// latter the answer is not to be given.
func (h *Handler) sent(ctx context.Context, iid string, out *Outgoing, pictures []int64, result []byte) error {
	if out.Makes == 0 && len(out.QR) == 0 {
		return nil
	}
	messages, ids := messagesOf(result)
	if out.Makes > 0 && len(ids) > 0 {
		if err := h.d.Holder.Ledger().Record(ctx, iid, out.Chat, ids, rules.Own); err != nil {
			// They are there: an error now would have the addon send them once more.
			h.d.Log.Error("addons v3: the messages the bot's holder sent are not noted, it cannot edit them", "addon", iid, "err", err)
		}
	}
	for i, picture := range out.QR {
		if i >= len(pictures) || picture.Message >= len(messages) {
			return echo.ErrNoPicture
		}
		if err := h.d.Media.Remember(ctx, pictures[i], messages[picture.Message]); err != nil {
			return err
		}
	}
	return nil
}

// messagesOf are the messages of a result, one or those of an album, and their numbers.
func messagesOf(result []byte) (messages []json.RawMessage, ids []int64) {
	if bytes.HasPrefix(result, []byte("[")) {
		if json.Unmarshal(result, &messages) != nil {
			return nil, nil
		}
	} else {
		messages = []json.RawMessage{result}
	}
	for _, m := range messages {
		var message struct {
			ID int64 `json:"message_id"`
		}
		if json.Unmarshal(m, &message) == nil && message.ID > 0 {
			ids = append(ids, message.ID)
		}
	}
	return messages, ids
}

// count tells Usage what came of a call, but for one the addon left before it came to anything.
func (h *Handler) count(iid string, t Target, status int, r *Refusal, err error) {
	switch {
	case errors.Is(err, context.Canceled):
	case r != nil:
		h.d.Usage.Done(iid, t, r.Status, r.Code)
	default:
		h.d.Usage.Done(iid, t, status, "")
	}
}
