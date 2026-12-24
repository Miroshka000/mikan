package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"mikan/internal/tgapi"
	"mikan/test/addons-net/command"
	"mikan/test/fakes/telegram"
)

const botToken = "123456:a-token-of-a-test"

// stand is the fake behind its handler, as a stand reaches it.
type stand struct {
	t   *testing.T
	url string
	bot *tgapi.Client
}

func newStand(t *testing.T) *stand {
	t.Helper()
	srv := httptest.NewServer(newHandler(telegram.New(telegram.Config{})))
	t.Cleanup(srv.Close)
	return &stand{t: t, url: srv.URL, bot: tgapi.NewClient(srv.URL, botToken, nil)}
}

// asks makes a request to the control and reads its answer into got, unless it is nil.
func (s *stand) asks(method, path, body string, got any) int {
	s.t.Helper()
	req, err := http.NewRequest(method, s.url+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if got != nil {
		if err := json.Unmarshal(raw, got); err != nil {
			s.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, raw)
		}
	}
	return resp.StatusCode
}

// pushes makes a push that is done and returns its answer.
func (s *stand) pushes(body string) map[string]any {
	s.t.Helper()
	var got map[string]any
	if code := s.asks(http.MethodPost, "/_/push", body, &got); code != http.StatusOK {
		s.t.Fatalf("push %s: %d", body, code)
	}
	return got
}

func (s *stand) updates(offset int64) []tgapi.Update {
	s.t.Helper()
	ups, err := s.bot.Updates(s.t.Context(), offset)
	if err != nil {
		s.t.Fatal(err)
	}
	return ups
}

// A person writes, presses a button, pays; the stand sees what the bot did.
func TestControlPlaysAPerson(t *testing.T) {
	s := newStand(t)
	s.pushes(`{"from":555,"username":"anna","lang":"ru","text":"/start"}`)
	ups := s.updates(0)
	if len(ups) != 1 || ups[0].Message.Text != "/start" || ups[0].Message.From.Username != "anna" {
		t.Fatalf("written: %+v", ups)
	}
	resp, err := http.Post(s.url+"/bot"+botToken+"/sendMessage", "application/json",
		strings.NewReader(`{"chat_id":555,"text":"Hello","reply_markup":{"inline_keyboard":[[{"text":"Menu","callback_data":"menu"}]]}}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var seen struct {
		Messages []struct {
			ID   int64  `json:"message_id"`
			Text string `json:"text"`
		} `json:"messages"`
	}
	s.asks(http.MethodGet, "/_/sent?chat=555", "", &seen)
	if len(seen.Messages) != 2 || seen.Messages[1].Text != "Hello" || seen.Messages[1].ID != 2 {
		t.Fatalf("the chat: %+v", seen)
	}
	s.pushes(`{"from":555,"press":"menu","message":2}`)
	s.pushes(`{"update":{"message":{"chat":{"id":555,"type":"private"},"from":{"id":555},"text":"raw"}}}`)
	ups = s.updates(ups[0].UpdateID + 1)
	if len(ups) != 2 || ups[0].CallbackQuery == nil || ups[0].CallbackQuery.Data != "menu" || ups[1].Message.Text != "raw" {
		t.Fatalf("pressed and pushed: %+v", ups)
	}
	var journal struct {
		Calls []struct {
			Method string         `json:"method"`
			Body   map[string]any `json:"body"`
		} `json:"calls"`
		Unknown []string `json:"unknown"`
	}
	s.asks(http.MethodGet, "/_/sent", "", &journal)
	if len(journal.Calls) != 1 || journal.Calls[0].Method != "sendMessage" || journal.Calls[0].Body["text"] != "Hello" || journal.Unknown == nil {
		t.Fatalf("the journal: %+v", journal)
	}
	s.asks(http.MethodGet, "/_/sent?from=1", "", &journal)
	if len(journal.Calls) != 0 {
		t.Fatalf("after the first: %+v", journal)
	}
	var invoice struct{ Result string }
	s.asks(http.MethodPost, "/bot"+botToken+"/createInvoiceLink", `{"currency":"XTR","title":"t","description":"d","payload":"p","prices":[{"label":"l","amount":5}]}`, &invoice)
	if got := s.pushes(`{"from":555,"pay":"` + invoice.Result + `"}`); got["charge"] != "charge-1" {
		t.Fatalf("paid: %v", got)
	}
}

// A method refuses so many calls, or until the stand lets it be; a chat has the bot as the stand says.
func TestControlOfFailuresAndChats(t *testing.T) {
	s := newStand(t)
	send := func() int {
		return s.asks(http.MethodPost, "/bot"+botToken+"/sendMessage", `{"chat_id":555,"text":"x"}`, nil)
	}
	done := func(path, body string) {
		t.Helper()
		if code := s.asks(http.MethodPost, path, body, nil); code != http.StatusOK {
			t.Fatalf("%s %s: %d", path, body, code)
		}
	}
	done("/_/fail", `{"method":"sendMessage","code":429,"retry_after":5,"times":1}`)
	if first, second := send(), send(); first != 429 || second != 200 {
		t.Fatalf("once: %d, %d", first, second)
	}
	done("/_/fail", `{"method":"sendMessage","code":500}`)
	if first, second := send(), send(); first != 500 || second != 500 {
		t.Fatalf("until told otherwise: %d, %d", first, second)
	}
	done("/_/fail", `{"method":"sendMessage"}`)
	if code := send(); code != 200 {
		t.Fatalf("let be: %d", code)
	}
	for bot, want := range map[string]bool{"administrator": true, "member": false, "left": false} {
		done("/_/chat", `{"id":-1001,"kind":"channel","title":"News","username":"news","bot":"`+bot+`","members":{"555":{"status":"member"}}}`)
		if m, err := s.bot.ChatMember(t.Context(), "@news", 555); (err == nil && m.In()) != want {
			t.Errorf("the bot is %s: %+v %v", bot, m, err)
		}
	}
}

// What the control does not understand it refuses, and does nothing.
func TestControlRefuses(t *testing.T) {
	s := newStand(t)
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/_/push", `{`},
		{"POST", "/_/push", `{"from":555}`},
		{"POST", "/_/push", `{"text":"x"}`},
		{"POST", "/_/push", `{"from":555,"text":"x","press":"y"}`},
		{"POST", "/_/push", `{"from":555,"txt":"x"}`},
		{"POST", "/_/push", `{"from":555,"press":"menu","message":9}`},
		{"POST", "/_/push", `{"from":555,"pay":"https://t.me/$none"}`},
		{"POST", "/_/fail", `{"code":429}`},
		{"POST", "/_/fail", `{"method":"sendMessage","code":200}`},
		{"POST", "/_/fail", `{"method":"sendMessage","times":2}`},
		{"POST", "/_/chat", `{"id":555,"kind":"channel"}`},
		{"POST", "/_/chat", `{"id":-1,"kind":"private"}`},
		{"POST", "/_/chat", `{"id":-1,"kind":"group","bot":"admin"}`},
		{"GET", "/_/sent?from=x", ""},
		{"GET", "/_/sent?from=-1", ""},
		{"GET", "/_/sent?chat=@news", ""},
	} {
		if code := s.asks(tc.method, tc.path, tc.body, nil); code != http.StatusBadRequest {
			t.Errorf("%s %s: %d", tc.path, tc.body, code)
		}
	}
	if ups := s.updates(0); len(ups) != 0 {
		t.Fatalf("pushed all the same: %+v", ups)
	}
}

// The whole program over HTTPS: a method it does not know is a 404 and a line of the log, which has no
// text, no token and no line a caller made; a stop waits for no getUpdates.
func TestProgram(t *testing.T) {
	cert, key, trusting := httpsFiles(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	out, in := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		err := run(ctx, []string{"-listen", "127.0.0.1:0", "-cert", cert, "-key", key}, in)
		in.Close()
		ended <- err
	}()
	first := make([]byte, 64)
	n, err := out.Read(first)
	addr := regexp.MustCompile(`127\.0\.0\.1:\d+`).FindString(string(first[:n]))
	if err != nil || addr == "" {
		t.Fatalf("it says %q %v", first[:n], err)
	}
	var log bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, _ = io.Copy(&log, out) // ends with the pipe
	}()
	call := func(method, body string) int {
		resp, err := trusting.Post("https://"+addr+"/bot"+botToken+"/"+method, "application/json", strings.NewReader(body))
		if err != nil {
			return 0
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if a, b, c := call("banChatMember", `{"chat_id":-1001}`), call("sendMessage", `{"chat_id":555,"text":"a private text"}`), call("a%0Ab", `{}`); a != 404 || b != 200 || c != 404 {
		t.Fatalf("answers: %d, %d, %d", a, b, c)
	}
	go call("getUpdates", `{"timeout":50}`)
	time.Sleep(50 * time.Millisecond) // the poll is on its way; one that comes later is refused as well
	stop()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(pollWait / 2):
		t.Fatal("it waits for a getUpdates")
	}
	<-read
	want := "\"banChatMember\" to \"-1001\": 404 Not Found\n\"sendMessage\" to \"555\"\n\"a\\nb\": 404 Not Found\n"
	if log.String() != want {
		t.Fatalf("the log:\n%s\nwant:\n%s", log.String(), want)
	}
}

func TestCommandLine(t *testing.T) {
	for _, args := range [][]string{{"-cert", "x"}, {"-key", "x"}, {"more"}, {"-no-such-flag"}} {
		if err := run(t.Context(), args, io.Discard); !command.IsUsage(err) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// httpsFiles are a certificate of 127.0.0.1 and its key as files, and a client that trusts it: httptest's.
func httpsFiles(t *testing.T) (cert, key string, trusting *http.Client) {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	pair := srv.TLS.Certificates[0]
	der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, kind string, der []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	return write("cert.pem", "CERTIFICATE", pair.Certificate[0]), write("key.pem", "PRIVATE KEY", der), srv.Client()
}
