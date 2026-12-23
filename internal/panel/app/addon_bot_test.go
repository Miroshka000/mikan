package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
	"mikan/test/fakes/telegram"
)

// The panel serves the Bot API to the process that holds the bot on the addon listener alone: its
// message goes to Telegram through the gateway with the value of the placeholder in it, and comes back
// without. A stop of the panel ends the getUpdates that waits.
func TestAddonListenerServesTheBot(t *testing.T) {
	const account, token = 500, "123456:REAL-token-of-the-bot"
	tg := telegram.New(telegram.Config{Token: token})
	api := httptest.NewServer(tg)
	defer api.Close()
	a := newHostedAddon(t, true)
	a.options.TelegramAPI = api.URL
	ctx, cancel := context.WithCancel(context.Background())
	botToken := "7" + v3auth.BotTokenMarker + strings.Repeat("B", v3auth.TokenChars-1) + "A"
	a.says("state.json", fmt.Sprintf(`{"adapters": {}, "host_features": ["addons-v3"], "installs": {"own-bot": {"runtime": "external", "owner": "bot",
		"addr": "127.0.0.1", "epoch": 1, "digest": "sha256:%s", "manifest_sha256": "%s", "bootstrap_sha256": "%s", "bot_token_sha256": "%s", "status": "running"}}}`,
		a.build, a.build, secure.SHA256Hex(addonHostBootstrap(1)), secure.SHA256Hex(botToken)))
	for _, q := range []string{
		`UPDATE addon_grants_v3 SET permissions = '{"bot:holder": {"limits": {"messages_per_day": 10}}, "bot:chats": {"limits": {"messages_per_day": 10}}}'`,
		`INSERT INTO addon_chat_grants (iid, chat_id, type, title, granted_at) SELECT iid, -100, 'group', 'Staff', 1 FROM addon_installs WHERE protocol = 3`,
		`INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES (500, 1, 1)`,
		`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (7, 'a', 'Ab3dEf6hIj9kLm2nOp5qRs8t', 0, 0, 0)`,
		`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (7, 500, 1)`,
	} {
		if _, err := a.st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]any{holder.SlotKey: "own-bot", tgate.KeyEnabled: true, tgate.KeyToken: token, settings.KeyDomain: "vpn.example", settings.KeyPanelPort: 443} {
		if err := settings.Set(ctx, settings.New(a.st.Q), key, value); err != nil {
			t.Fatal(err)
		}
	}
	a.restart()
	stopped := make(chan struct{})
	go func() { defer close(stopped); a.p.Gateway.Run(ctx) }()
	defer func() { cancel(); <-stopped }()
	for deadline := time.Now().Add(10 * time.Second); !a.p.Gateway.Status().Running; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the bot does not run: %+v", a.p.Gateway.Status())
		}
	}

	listener := addonListener([]netip.AddrPort{netip.MustParseAddrPort(addonHostAddr)}, a.p.addonRoutes(), slog.New(slog.DiscardHandler))
	call := func(h http.Handler, method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://"+addonHostAddr+method, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	got := call(listener, "/bot"+botToken+"/sendMessage", fmt.Sprintf(`{"chat_id":%d,"text":"{{mikan:sub_link}}"}`, account))
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "{{mikan:sub_link}}") {
		t.Errorf("sendMessage: %d %s", got.Code, got.Body)
	}
	if sent := tg.Messages(account); len(sent) != 1 || !strings.HasPrefix(fmt.Sprint(sent[0]["text"]), "https://vpn.example/"+subPath+"/") {
		t.Errorf("Telegram has %v", sent)
	}
	const post = `{"chat_id":-100,"text":"an order"}`
	if got := call(listener, "/bot"+botToken+"/sendMessage", post); got.Code != http.StatusOK {
		t.Errorf("a post to a granted chat: %d %s", got.Code, got.Body)
	}
	tg.Migrate(-100, -1009)
	if got := call(listener, "/bot"+botToken+"/sendMessage", post); got.Code != http.StatusBadRequest {
		t.Errorf("a post to a chat with another number: %d %s", got.Code, got.Body)
	}
	if got := call(listener, "/bot"+botToken+"/sendMessage", post); got.Code != http.StatusForbidden {
		t.Errorf("a post to it after that: %d %s", got.Code, got.Body)
	}
	for name, path := range map[string]string{"a file": "/file/bot" + botToken + "/photos/1", "no such path": "/admin/"} {
		if got := call(listener, path, ""); got.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", name, got.Code, got.Body)
		}
	}
	if got := call(a.p.Handler, "/bot"+botToken+"/getMe", ""); got.Code != http.StatusNotFound || strings.Contains(got.Body.String(), "mikan_test_bot") {
		t.Errorf("on the main listener: %d %s", got.Code, got.Body)
	}
	a.p.closeAddonPolls()
	if got := call(listener, "/bot"+botToken+"/getUpdates", `{"timeout":50}`); got.Code != http.StatusBadGateway {
		t.Errorf("getUpdates as the panel stops: %d %s", got.Code, got.Body)
	}
}
