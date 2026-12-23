//go:build tgrecord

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
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/tgtext"
)

// sampleUser is the account the samples mention. Telegram mentions only whom the bot knows, so
// the one the bot writes to stands in for it on the way there and back.
const sampleUser = 123456789

const (
	callTimeout = 30 * time.Second
	maxAnswer   = 1 << 20
	// tries is how many times a call is made that Telegram did not answer or put off.
	tries = 5
)

type bot struct {
	base string // with the token: it stays out of every error
	http *http.Client
}

func newBot(api, token string) *bot {
	return &bot{base: api + "/bot" + token + "/", http: &http.Client{Timeout: callTimeout}}
}

// refusal is an answer of Telegram that is no result.
type refusal struct {
	code        int
	description string
	retryAfter  time.Duration
}

func (r *refusal) Error() string { return fmt.Sprintf("telegram %d: %s", r.code, r.description) }

// lastChat is the private chat somebody wrote to the bot from last.
func (b *bot) lastChat(ctx context.Context) (int64, error) {
	var updates []struct {
		Message struct {
			Chat struct {
				ID   int64  `json:"id"`
				Type string `json:"type"`
			} `json:"chat"`
		} `json:"message"`
	}
	if err := b.call(ctx, "getUpdates", map[string]any{"allowed_updates": []string{"message"}}, &updates); err != nil {
		return 0, err
	}
	for _, u := range slices.Backward(updates) {
		if u.Message.Chat.Type == "private" {
			return u.Message.Chat.ID, nil
		}
	}
	return 0, errors.New("nobody wrote to the bot in the last day: write it a word and start again")
}

// send sends a text and tells what became of it. An error is for no answer at all.
func (b *bot) send(ctx context.Context, chat int64, t text) (answer, error) {
	call := map[string]any{
		"chat_id": chat, "text": strings.ReplaceAll(t.Text, strconv.Itoa(sampleUser), strconv.FormatInt(chat, 10)),
		"disable_notification": true, "link_preview_options": map[string]bool{"is_disabled": true},
	}
	if t.Mode != "" {
		call["parse_mode"] = t.Mode
	}
	if t.Sent != nil {
		call["entities"] = swapUser(t.Sent, sampleUser, chat)
	}
	var message answer
	err := b.call(ctx, "sendMessage", call, &message)
	var refused *refusal
	if errors.As(err, &refused) && refused.code == http.StatusBadRequest {
		return answer{Description: refused.description}, nil
	}
	message.Entities = swapUser(message.Entities, chat, sampleUser)
	return message, err
}

func swapUser(entities []tgtext.Entity, from, to int64) []tgtext.Entity {
	out := slices.Clone(entities)
	for i := range out {
		if out[i].User.ID == from {
			out[i].User.ID = to
		}
	}
	return out
}

// call makes a call and makes it again when Telegram asks to wait or gives no answer.
func (b *bot) call(ctx context.Context, method string, in, out any) error {
	var err error
	for try := range tries {
		if err = b.once(ctx, method, in, out); err == nil {
			return nil
		}
		wait := time.Duration(try+1) * time.Second
		var refused *refusal
		if errors.As(err, &refused) {
			if refused.code < http.StatusInternalServerError && refused.retryAfter == 0 {
				return err
			}
			wait = max(wait, refused.retryAfter)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return err
}

func (b *bot) once(ctx context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("the token does not fit into an address")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := b.http.Do(request)
	if err != nil {
		// The error of net/http quotes the address, and the address has the token in it.
		var inside *url.Error
		if errors.As(err, &inside) {
			err = inside.Err
		}
		return fmt.Errorf("%s: %w", method, err)
	}
	defer response.Body.Close()
	var got struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(&got); err != nil {
		return fmt.Errorf("%s: status %d, no answer of the Bot API: %w", method, response.StatusCode, err)
	}
	if !got.OK {
		return &refusal{code: got.ErrorCode, description: got.Description, retryAfter: time.Duration(got.Parameters.RetryAfter) * time.Second}
	}
	return json.Unmarshal(got.Result, out)
}
