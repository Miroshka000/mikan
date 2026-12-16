package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// botAPI calls the Telegram-compatible proxy of the panel, /bot<n>:mbt_…/<method>
// on the addons listener (the addons-v3/bot docs). Telegram itself is closed to addons by egress
// (the addons-v3/proxy docs), and the proxy is what enforces bot_methods.yaml.
type botAPI struct {
	base string // MIKAN_API + "/bot" + token: never log it
	http *http.Client
}

func newBotAPI(apiBase, token string, client *http.Client) *botAPI {
	return &botAPI{base: apiBase + "/bot" + token + "/", http: client}
}

// botReply is the Bot API envelope. Refusals of the proxy come in it too (the
// addons-v3/bot docs): error_code is the HTTP status, description starts with the
// panel's error code and a colon, a 429 carries parameters.retry_after.
type botReply struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// panelCodePrefix matches the panel's code at the start of a description, such as
// "chat_denied: …". Telegram's own descriptions start with a capital ("Forbidden: …").
var panelCodePrefix = regexp.MustCompile(`^([a-z][a-z0-9_]*):`)

type botError struct {
	method      string
	code        int    // HTTP status
	panelCode   string // empty for Telegram's own errors
	description string
	retryAfter  time.Duration
}

func (e *botError) Error() string {
	return fmt.Sprintf("bot %s: %d %s", e.method, e.code, e.description)
}

func (e *botError) retryable() bool {
	return e.code == http.StatusTooManyRequests || e.code >= http.StatusInternalServerError
}

func (e *botError) fatal() bool { return fatalCodes[e.panelCode] }

func newBotError(method string, reply botReply) *botError {
	e := &botError{
		method:      method,
		code:        reply.ErrorCode,
		description: reply.Description,
		retryAfter:  time.Duration(reply.Parameters.RetryAfter) * time.Second,
	}
	if m := panelCodePrefix.FindStringSubmatch(reply.Description); m != nil {
		e.panelCode = m[1]
	}
	return e
}

func (b *botAPI) call(ctx context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("bot %s: encode: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+method, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("bot %s: %w", method, stripURL(err))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.http.Do(req)
	if err != nil {
		return fmt.Errorf("bot %s: %w", method, stripURL(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return fmt.Errorf("bot %s: read: %w", method, err)
	}
	return decodeBotReply(method, resp, body, out)
}

func decodeBotReply(method string, resp *http.Response, body []byte, out any) error {
	var reply botReply
	if err := json.Unmarshal(body, &reply); err != nil {
		return fmt.Errorf("bot %s: HTTP %d, body is not a Bot API reply: %w", method, resp.StatusCode, err)
	}
	if !reply.OK {
		return newBotError(method, reply)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(reply.Result, out); err != nil {
		return fmt.Errorf("bot %s: decode result: %w", method, err)
	}
	return nil
}

// stripURL drops the request URL from transport errors: it carries the bot
// token, and the SDK's logs never contain tokens (the addons-v3/examples docs).
func stripURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("%s: %w", urlErr.Op, urlErr.Err)
	}
	return err
}

// Telegram types: only the fields the example reads or sends.

type update struct {
	UpdateID      int64       `json:"update_id"`
	Message       *tgMessage  `json:"message"`
	CallbackQuery *tgCallback `json:"callback_query"`
	// Mikan is added by the panel to every private update (the addons-v3/bot docs); Telegram
	// frameworks skip unknown fields, an SDK reads it.
	Mikan *mikanField `json:"mikan"`
}

type mikanField struct {
	Account     string      `json:"account"`
	Interaction string      `json:"interaction"`
	Link        *linkResult `json:"link"`
}

// linkResult is the outcome of a link code or a subscription address that the
// panel intercepted; the text the holder sees is a plain /start (the addons-v3/bot docs).
type linkResult struct {
	Result string `json:"result"` // linked, already, expired, invalid, limit, asked
	User   int64  `json:"user"`
}

type tgChat struct {
	ID int64 `json:"id"`
}

type tgMessage struct {
	MessageID int64  `json:"message_id"`
	Chat      tgChat `json:"chat"`
	Text      string `json:"text"`
}

type tgCallback struct {
	ID      string     `json:"id"`
	Data    string     `json:"data"`
	Message *tgMessage `json:"message"`
}

type outgoing struct {
	ChatID      int64           `json:"chat_id"`
	ThreadID    int64           `json:"message_thread_id,omitempty"`
	Text        string          `json:"text"`
	ReplyMarkup *inlineKeyboard `json:"reply_markup,omitempty"`
}

type inlineKeyboard struct {
	Rows [][]button `json:"inline_keyboard"`
}

type button struct {
	Text         string    `json:"text"`
	CallbackData string    `json:"callback_data,omitempty"`
	URL          string    `json:"url,omitempty"`
	CopyText     *copyText `json:"copy_text,omitempty"`
}

type copyText struct {
	Text string `json:"text"`
}

// send retries once after a short 429: the message was not sent, so repeating it is safe.
// A longer wait (a spent daily budget) is returned to the caller.
func (b *botAPI) send(ctx context.Context, msg outgoing) error {
	err := b.call(ctx, "sendMessage", msg, nil)
	var tgErr *botError
	if !errors.As(err, &tgErr) || tgErr.code != http.StatusTooManyRequests || tgErr.retryAfter > maxRetryWait {
		return err
	}
	if err := sleepCtx(ctx, tgErr.retryAfter); err != nil {
		return err
	}
	return b.call(ctx, "sendMessage", msg, nil)
}

func (b *botAPI) answerCallback(ctx context.Context, id string) error {
	return b.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": id}, nil)
}

// getUpdates long-polls the holder's buffer. Only private updates of the holder
// arrive; Stars payments, live link codes and «~» buttons stay with the panel.
func (b *botAPI) getUpdates(ctx context.Context, offset int64, timeoutSec int) ([]update, error) {
	var updates []update
	params := map[string]any{
		"offset":          offset,
		"timeout":         timeoutSec,
		"allowed_updates": []string{"message", "callback_query"},
	}
	err := b.call(ctx, "getUpdates", params, &updates)
	return updates, err
}
