//go:build tgrecord

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testToken = "12345:secret"
	testChat  = 987654321
)

// fakeTelegram answers sendMessage with the text itself, refuses "bad" and puts off "slow"
// once. sent are the bodies it got.
func fakeTelegram(t *testing.T) (b *bot, sent *[]string) {
	t.Helper()
	sent = &[]string{}
	putOff := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bot"+testToken+"/getUpdates" {
			fmt.Fprint(w, `{"ok":true,"result":[{"message":{"chat":{"id":-5,"type":"group"}}},{"message":{"chat":{"id":987654321,"type":"private","first_name":"Ann"}}},{"message":{"chat":{"id":-6,"type":"group"}}}]}`)
			return
		}
		var in struct {
			Chat int64  `json:"chat_id"`
			Text string `json:"text"`
			Mode string `json:"parse_mode"`
		}
		raw := json.RawMessage{}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Error(err)
		}
		*sent = append(*sent, string(raw))
		if err := json.Unmarshal(raw, &in); err != nil || in.Chat != testChat || r.URL.Path != "/bot"+testToken+"/sendMessage" {
			t.Errorf("%s: %s (%v)", r.URL.Path, raw, err)
		}
		switch {
		case in.Text == "bad":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: can't"}`)
		case in.Text == "slow" && !putOff:
			putOff = true
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":1}}`)
		default:
			text, _ := json.Marshal(in.Text)
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":1,"chat":{"id":987654321,"first_name":"Ann"},"text":%s,
				"entities":[{"type":"text_mention","offset":0,"length":1,"user":{"id":987654321,"first_name":"Ann","username":"ann"}}]}}`, text)
		}
	}))
	t.Cleanup(server.Close)
	return newBot(server.URL, testToken), sent
}

func samplesIn(t *testing.T, samples string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(samples), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRecord(t *testing.T) {
	b, sent := fakeTelegram(t)
	dir := samplesIn(t, `[{"mode":"HTML","text":"<a href=\"tg://user?id=123456789\">x</a>","plain":"x","note":"n"},{"text":"bad"},{"text":"slow"},
		{"text":"y","sent":[{"type":"text_mention","offset":0,"length":1,"user":{"id":123456789}}]},{"text":"z","sent":[]},{"text":"z"}]`)
	if err := run(context.Background(), b, dir, false, 0); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 6 { // "slow" twice, "z" once
		t.Fatalf("%d messages: %q", len(*sent), *sent)
	}
	if first := (*sent)[0]; !strings.Contains(first, "tg://user?id=987654321") || !strings.Contains(first, `"parse_mode":"HTML"`) {
		t.Errorf("the first message: %s", first)
	}
	if fourth := (*sent)[4]; !strings.Contains(fourth, `"user":{"id":987654321}`) || strings.Contains(fourth, "parse_mode") {
		t.Errorf("the message with entities: %s", fourth)
	}
	raw, err := os.ReadFile(filepath.Join(dir, answersFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) != 8 || lines[0] != "[" || lines[6] != "]" || !json.Valid(raw) {
		t.Fatalf("the file of answers: %s", raw)
	}
	for _, personal := range []string{"987654321", "Ann", "ann", "secret"} {
		if strings.Contains(strings.ReplaceAll(string(raw), "tg://user?id=987654321", ""), personal) {
			t.Errorf("%q is in the file of answers: %s", personal, raw)
		}
	}
	if want := `{"text":"bad","answer":{"description":"Bad Request: can't"}},`; lines[2] != want {
		t.Errorf("the refusal: %s, want %s", lines[2], want)
	}

	// The next run has nothing to do, one that starts over does it all.
	*sent = nil
	if err := run(context.Background(), b, dir, false, 0); err != nil || len(*sent) != 0 {
		t.Errorf("a second run sent %q (%v)", *sent, err)
	}
	if err := run(context.Background(), b, dir, true, 0); err != nil || len(*sent) != 5 {
		t.Errorf("a run from the start sent %q (%v)", *sent, err)
	}
	if again, _ := os.ReadFile(filepath.Join(dir, answersFile)); string(again) != string(raw) {
		t.Errorf("the same answers make another file:\n%s\nand\n%s", raw, again)
	}
}

// What is recorded stays when the rest fails, and no error has the token.
func TestRecordStops(t *testing.T) {
	b, sent := fakeTelegram(t)
	dir := samplesIn(t, `[{"text":"a"},{"text":"b"}]`)
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if err := run(ctx, b, dir, false, 0); err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("a stopped run: %v", err)
	}
	ctx, stop = context.WithCancel(context.Background())
	defer stop()
	b.http.Transport = stopAfter{http.DefaultTransport, sent, stop}
	if err := run(ctx, b, dir, false, 0); err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("a run stopped after a message: %v", err)
	}
	book, err := readAnswers(filepath.Join(dir, answersFile))
	if err != nil || len(book) != 1 || book[0].Text != "a" {
		t.Errorf("kept %v (%v)", book, err)
	}
}

// stopAfter stops the run when the first message is through.
type stopAfter struct {
	http.RoundTripper
	sent *[]string
	stop func()
}

func (s stopAfter) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := s.RoundTripper.RoundTrip(r)
	if err == nil && len(*s.sent) == 1 {
		body := response.Body
		response.Body = closeThen{body, s.stop}
	}
	return response, err
}

type closeThen struct {
	readCloser
	then func()
}

type readCloser interface {
	Read([]byte) (int, error)
	Close() error
}

func (c closeThen) Close() error {
	defer c.then()
	return c.readCloser.Close()
}
