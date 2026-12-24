//go:build linux && addonssdk

package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	controlTimeout = 10 * time.Second
	controlMax     = 8 << 20
)

// toTelegram asks the control of the fake Telegram (test/fakes/cmd/telegram); in nil is a question.
func toTelegram(ctx context.Context, what string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()
	method, body := http.MethodGet, io.Reader(http.NoBody)
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		method, body = http.MethodPost, bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, here.telegram+"/_/"+what, body)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, controlMax))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the fake Telegram answers %s with %d: %s", what, response.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// message is one of a chat, as people see it.
type message struct {
	ID     int64  `json:"message_id"`
	Text   string `json:"text"`
	Markup struct {
		Rows [][]button `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
	URL  string `json:"url"`
	Copy struct {
		Text string `json:"text"`
	} `json:"copy_text"`
}

// button is the first ok takes, nil without one.
func (m message) button(ok func(button) bool) *button {
	for _, row := range m.Markup.Rows {
		for _, b := range row {
			if ok(b) {
				return &b
			}
		}
	}
	return nil
}

// pressing is a button that sends data that begins and ends so.
func pressing(prefix, suffix string) func(button) bool {
	return func(b button) bool {
		return b.Data != "" && strings.HasPrefix(b.Data, prefix) && strings.HasSuffix(b.Data, suffix)
	}
}

// chat is one of Telegram's, read message by message.
type chat struct {
	id   int64
	seen int64 // the last message a test has got to
}

// lastPerson numbers the subscribers: every test has its own, whom nobody else writes to.
var lastPerson int64 = 5000

func newPerson() *chat {
	lastPerson++
	return &chat{id: lastPerson}
}

func (c *chat) messages(t *testing.T) []message {
	t.Helper()
	var shown struct {
		Messages []message `json:"messages"`
	}
	if err := toTelegram(t.Context(), "sent?chat="+strconv.FormatInt(c.id, 10), nil, &shown); err != nil {
		t.Fatal(err)
	}
	return shown.Messages
}

// catchUp gets the test to the last message there is.
func (c *chat) catchUp(t *testing.T) {
	t.Helper()
	if all := c.messages(t); len(all) > 0 {
		c.seen = all[len(all)-1].ID
	}
}

func (c *chat) push(t *testing.T, does map[string]any) {
	t.Helper()
	does["from"] = c.id
	if err := toTelegram(t.Context(), "push", does, nil); err != nil {
		t.Fatal(err)
	}
}

func (c *chat) says(t *testing.T, text string) {
	t.Helper()
	c.push(t, map[string]any{"text": text})
}

func (c *chat) presses(t *testing.T, under message, b *button) {
	t.Helper()
	c.push(t, map[string]any{"press": b.Data, "message": under.ID})
}

// next waits for a message ok takes, past those the test has got to.
func (c *chat) next(t *testing.T, what string, ok func(message) bool) message {
	t.Helper()
	return c.within(t, patience, what, ok)
}

func (c *chat) within(t *testing.T, limit time.Duration, what string, ok func(message) bool) (found message) {
	t.Helper()
	var all []message
	if !until(limit, func() bool {
		all = c.messages(t)
		for _, m := range all {
			if m.ID > c.seen && ok(m) {
				found, c.seen = m, m.ID
				return true
			}
		}
		return false
	}) {
		t.Fatalf("%s does not come to %d, who has %s", what, c.id, texts(all))
	}
	return found
}

// saying is a message that has the text in it.
func saying(text string) func(message) bool {
	return func(m message) bool { return strings.Contains(m.Text, text) }
}

// offering is a message with a button that sends data of this form.
func offering(prefix, suffix string) func(message) bool {
	return func(m message) bool { return m.button(pressing(prefix, suffix)) != nil }
}

func count(messages []message, ok func(message) bool) (n int) {
	for _, m := range messages {
		if ok(m) {
			n++
		}
	}
	return n
}

// texts are the messages for the failure of a test, cut before an address may stand in them.
func texts(messages []message) string {
	var b strings.Builder
	for _, m := range messages {
		line, _, _ := strings.Cut(m.Text, "\n")
		fmt.Fprintf(&b, "%d %.80q; ", m.ID, line)
	}
	return b.String()
}

// madeCall is a call of the bot's.
type madeCall struct {
	Method  string         `json:"method"`
	Body    map[string]any `json:"body"`
	Refused *struct {
		Code int `json:"code"`
	} `json:"refused"`
}

// madeCalls are the calls of the bot after the first from ones, and the methods Telegram does not have.
func madeCalls(t *testing.T, from int) (calls []madeCall, unknown []string) {
	t.Helper()
	var made struct {
		Calls   []madeCall `json:"calls"`
		Unknown []string   `json:"unknown"`
	}
	if err := toTelegram(t.Context(), "sent?from="+strconv.Itoa(from), nil, &made); err != nil {
		t.Fatal(err)
	}
	return made.Calls, made.Unknown
}

// subscriber is a person with a subscription.
type subscriber struct {
	*chat
	user int64
	url  string // of the subscription
}

// subTokens are the secrets in the addresses of all the subscriptions made here.
var subTokens []string

// newUser makes a subscription nobody has linked, and gives its number and address.
func newUser(t *testing.T) (id int64, address string) {
	t.Helper()
	var made struct {
		ID     int64  `json:"id"`
		SubURL string `json:"sub_url"`
	}
	here.call(t, http.MethodPost, "/api/v1/users", map[string]any{"name": fmt.Sprintf("stand-%d", len(subTokens)+1), "tariff_id": here.tariff}, &made)
	if made.SubURL == "" {
		t.Fatal("the subscription has no address")
	}
	subTokens = append(subTokens, made.SubURL[strings.LastIndex(made.SubURL, "/")+1:])
	return made.ID, made.SubURL
}

// expiry is when a subscription ends.
func expiry(t *testing.T, user int64) time.Time {
	t.Helper()
	var u struct {
		ExpiresAt time.Time `json:"expires_at"`
	}
	here.call(t, http.MethodGet, fmt.Sprintf("/api/v1/users/%d", user), nil, &u)
	return u.ExpiresAt
}

// newLink is a subscription, and what its owner sends the bot to link it: the code its page gives.
func newLink(t *testing.T) (s subscriber, start string) {
	t.Helper()
	s = subscriber{chat: newPerson()}
	s.user, s.url = newUser(t)
	raw, err := here.panel.Page(t.Context(), s.url+"/info")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Telegram string `json:"telegram"`
	}
	readJSON(t, raw, &page)
	_, code, there := strings.Cut(page.Telegram, "?start=")
	if !there {
		t.Fatal("the page of the subscription leads to no bot")
	}
	return s, "/start " + code
}
