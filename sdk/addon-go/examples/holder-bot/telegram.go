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

const (
	pollSeconds   = 25
	callTimeout   = 40 * time.Second // over a poll, with room for the answer
	answerMax     = 16 << 20
	shortWaitMax  = 10 * time.Second // a longer wait after a 429 is left to the caller
	callbackBytes = 64               // the most Telegram takes in callback_data
	connections   = 32               // the panel closes those past 128 of one address, the calls of the API among them
)

// telegram calls the Bot API through the panel, which checks every call. A framework for Telegram
// takes the same address and token; the example has none, to stay without dependencies.
type telegram struct {
	base string // with the token in it: it goes into no journal
	http *http.Client
}

// newTelegram takes what App.BotAPI gives: both are "" when the addon does not hold the bot.
func newTelegram(base, token string) *telegram {
	// The panel is reached directly: the proxy of the environment leads outside.
	t := &telegram{http: &http.Client{Timeout: callTimeout, Transport: &http.Transport{MaxConnsPerHost: connections, MaxIdleConnsPerHost: connections}}}
	if token != "" {
		t.base = base + "/bot" + token + "/"
	}
	return t
}

// telegramError is a refusal in the form of the Bot API, of Telegram or of the panel.
type telegramError struct {
	method      string
	status      int
	panelCode   string // "" for a refusal of Telegram itself
	description string
	retryAfter  time.Duration
}

func (e *telegramError) Error() string {
	return fmt.Sprintf("%s: %d %s", e.method, e.status, e.description)
}

// final tells that the same call would be refused again.
func (e *telegramError) final() bool {
	return e.status != http.StatusTooManyRequests && e.status < http.StatusInternalServerError
}

// codeAhead is the code of the panel at the start of a description, as in "chat_denied: …". The
// descriptions of Telegram start with a capital.
var codeAhead = regexp.MustCompile(`^([a-z][a-z0-9_]*):`)

func (t *telegram) call(ctx context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+method, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%s: %w", method, withoutURL(err))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", method, withoutURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	var reply struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, answerMax)).Decode(&reply); err != nil {
		return fmt.Errorf("%s: HTTP %d without an answer of the Bot API: %w", method, resp.StatusCode, err)
	}
	if !reply.OK {
		refused := &telegramError{method: method, status: resp.StatusCode, description: reply.Description,
			retryAfter: time.Duration(reply.Parameters.RetryAfter) * time.Second}
		if m := codeAhead.FindStringSubmatch(reply.Description); m != nil {
			refused.panelCode = m[1]
		}
		return refused
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(reply.Result, out)
}

// withoutURL is an error of the transport without the address, which has the token in it.
func withoutURL(err error) error {
	var at *url.Error
	if errors.As(err, &at) {
		return at.Err
	}
	return err
}

type message struct {
	ChatID   int64     `json:"chat_id"`
	ThreadID int64     `json:"message_thread_id,omitempty"`
	Text     string    `json:"text"`
	Keyboard *keyboard `json:"reply_markup,omitempty"`
}

type keyboard struct {
	Rows [][]button `json:"inline_keyboard"`
}

type button struct {
	Text     string    `json:"text"`
	Callback string    `json:"callback_data,omitempty"`
	URL      string    `json:"url,omitempty"`
	Copy     *copyText `json:"copy_text,omitempty"`
}

type copyText struct {
	Text string `json:"text"`
}

// send tries once more after a short 429: the message has not gone out then. After any other
// failure it may have, and a repeat would show it twice.
func (t *telegram) send(ctx context.Context, m message) error {
	err := t.call(ctx, "sendMessage", m, nil)
	var refused *telegramError
	if !errors.As(err, &refused) || refused.status != http.StatusTooManyRequests || refused.retryAfter > shortWaitMax {
		return err
	}
	if err := sleep(ctx, refused.retryAfter); err != nil {
		return err
	}
	return t.call(ctx, "sendMessage", m, nil)
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
