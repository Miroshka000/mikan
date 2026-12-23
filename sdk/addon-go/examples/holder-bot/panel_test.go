package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go"
)

const (
	testToken = "1:mbt_test"
	testWait  = 10 * time.Second
	pollWait  = 50 * time.Millisecond // of the stub, for a poll with nothing to give
)

// panel is a stub with what the example asks of the real one. It answers the operations by answers
// and keeps the calls.
type panel struct {
	t       *testing.T
	scopes  []string
	answers map[string]any // by "METHOD path"
	refuse  map[string]any // by the method of the Bot API, once: the whole answer, with its status in error_code

	onCall func(method string) // of the Bot API, before its answer
	stop   func()              // ends the addon as SIGTERM does
	done   chan struct{}       // Run has returned

	mu    sync.Mutex
	queue map[string][]any // items by the lane, "bot" for the updates
	calls []call
	moved chan struct{}
}

// call is a request the stub got. Of the Bot API path is the method alone.
type call struct {
	path   string
	header http.Header
	body   map[string]any
}

func (c call) text() string { text, _ := c.body["text"].(string); return text }

// buttons are the buttons of a message by their text, each as its callback_data, url or copy_text.
func (c call) buttons() map[string]string {
	out := map[string]string{}
	markup, _ := c.body["reply_markup"].(map[string]any)
	rows, _ := markup["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			b := b.(map[string]any)
			value, _ := b["callback_data"].(string)
			if link, ok := b["url"].(string); ok {
				value = link
			}
			if copied, ok := b["copy_text"].(map[string]any); ok {
				value = copied["text"].(string)
			}
			out[b["text"].(string)] = value
		}
	}
	return out
}

// startHolder runs the example against a stub until the test ends.
func startHolder(t *testing.T, p *panel) *panel {
	t.Helper()
	p.t, p.queue, p.moved = t, map[string][]any{}, make(chan struct{})
	if p.scopes == nil {
		p.scopes = []string{"bot:holder", "bot:notices", "bot:chats", "accounts:read", "billing:invoice"}
	}
	server := httptest.NewServer(p)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	for name, value := range map[string]string{"bootstrap": "mab_test", "bot_token": testToken} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MIKAN_BOT_API", server.URL)
	t.Setenv("MIKAN_BOT_TOKEN_FILE", "")
	h := newHolder(addon.WithPanel(server.URL), addon.WithBootstrapFile(filepath.Join(dir, "bootstrap")), addon.WithLogger(slog.New(slog.DiscardHandler)))
	ctx, stop := context.WithCancel(t.Context())
	p.stop, p.done = stop, make(chan struct{})
	go func() {
		if err := h.addon.Run(ctx); err != nil {
			t.Errorf("Run gives %v", err)
		}
		close(p.done)
	}()
	t.Cleanup(func() { stop(); <-p.done })
	return p
}

// give puts an item into a lane, or an update into the lane bot.
func (p *panel) give(lane, item string) {
	p.t.Helper()
	var parsed any
	if err := json.Unmarshal([]byte(item), &parsed); err != nil {
		p.t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue[lane] = append(p.queue[lane], parsed)
}

// wait gives the first n calls of path, once there are as many.
func (p *panel) wait(path string, n int) []call {
	p.t.Helper()
	late := time.After(testWait)
	for {
		p.mu.Lock()
		var found []call
		for _, c := range p.calls {
			if c.path == path {
				found = append(found, c)
			}
		}
		moved := p.moved
		p.mu.Unlock()
		if len(found) >= n {
			return found
		}
		select {
		case <-moved:
		case <-late:
			p.t.Fatalf("%d calls of %s, want %d: %+v", len(found), path, n, found)
		}
	}
}

func (p *panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c := call{path: r.Method + " " + r.URL.Path, header: r.Header}
	_ = json.NewDecoder(r.Body).Decode(&c.body) // most have none
	method, ofBot := strings.CutPrefix(r.URL.Path, "/bot"+testToken+"/")
	if ofBot {
		c.path = method
	} else if auth := r.Header.Get("Authorization"); auth != "Bootstrap mab_test" && auth != "Bearer mat_test" {
		p.t.Errorf("%s has the credential %q", c.path, auth)
	}
	p.mu.Lock()
	p.calls = append(p.calls, c)
	close(p.moved)
	p.moved = make(chan struct{})
	p.mu.Unlock()

	switch {
	case c.path == "getUpdates":
		p.reply(w, http.StatusOK, map[string]any{"ok": true, "result": p.take("bot")})
	case ofBot:
		if p.onCall != nil {
			p.onCall(method)
		}
		p.replyBot(w, method)
	case c.path == "POST /api/v1/addon/session":
		p.reply(w, http.StatusOK, p.session())
	case c.path == "POST /api/v1/addon/inbox/poll":
		p.reply(w, http.StatusOK, map[string]any{"items": p.take(c.body["lanes"].([]any)[0].(string))})
	case p.answers[c.path] != nil:
		p.reply(w, http.StatusOK, p.answers[c.path])
	case c.path == "GET /api/v1/addon/settings":
		p.reply(w, http.StatusOK, map[string]any{"values": map[string]any{}, "secrets": map[string]any{}})
	case strings.HasPrefix(c.path, "POST /api/v1/addon/"): // ack, an answer to an item, the status
		p.reply(w, http.StatusOK, map[string]any{})
	default:
		p.t.Errorf("the example calls %s", c.path)
		p.reply(w, http.StatusNotFound, map[string]any{"detail": "not_found"})
	}
}

func (p *panel) replyBot(w http.ResponseWriter, method string) {
	p.mu.Lock()
	refusal, _ := p.refuse[method].(map[string]any)
	delete(p.refuse, method)
	p.mu.Unlock()
	if refusal != nil {
		p.reply(w, refusal["error_code"].(int), refusal)
		return
	}
	p.reply(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"message_id": 1}})
}

// take gives what is in a lane, after a while when it is empty.
func (p *panel) take(lane string) []any {
	for began := time.Now(); ; time.Sleep(time.Millisecond) {
		p.mu.Lock()
		items := p.queue[lane]
		delete(p.queue, lane)
		p.mu.Unlock()
		if len(items) > 0 {
			return items
		}
		if time.Since(began) > pollWait {
			return []any{}
		}
	}
}

func (p *panel) session() any {
	scopes := []any{}
	for _, scope := range p.scopes {
		scopes = append(scopes, map[string]any{"scope": scope})
	}
	return map[string]any{
		"token": "mat_test", "expires_in": 900, "addon_api": "3.0", "features": []any{},
		"addon":  map[string]any{"iid": "holder-bot", "ref": "example/holder-bot", "version": "0.1.0", "epoch": 1},
		"grant":  map[string]any{"rev": 1, "state": "active", "scopes": scopes, "denied_optional": []any{}, "inactive": []any{}},
		"limits": map[string]any{"rps": 200, "mutations": 5},
		"inbox":  map[string]any{"lanes": []any{"control", "events"}, "max_wait_ms": 25000},
	}
}

func (p *panel) reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the addon may have gone
}
