//go:build linux && addonssdk

package driver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/test/addons-net/panelapi"
)

// ownBotEnv is what the installation of own-bot.mdx gives its process, once it is there.
var ownBotEnv map[string]string

// ownBot does the steps of own-bot.mdx: the manifest of the page, the credentials, and the handshake a bot
// without the SDK makes by hand.
func ownBot(t *testing.T) map[string]string {
	t.Helper()
	if ownBotEnv != nil {
		return ownBotEnv
	}
	iid := approve(t, panelapi.Approval{Manifest: fileOf(t, "own-bot/mikan.addon.json"), TakeHolder: true})
	env := credentials(t, iid)
	handshake(t, env, `{"sdk":"curl","addon_api":["3.0"]}`)
	ownBotEnv = env
	return env
}

// handshake begins a session by the credentials of env and gives its token. The panel looks at the host's
// files once a second, and takes six handshakes a minute.
func handshake(t *testing.T, env map[string]string, body string) (token string) {
	t.Helper()
	var status int
	if !until(startWait, func() bool {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env["MIKAN_API"]+pathSession, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bootstrap "+credential(t, env["MIKAN_BOOTSTRAP_FILE"]))
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		status = response.StatusCode
		if status != http.StatusOK {
			seconds, _ := strconv.Atoi(response.Header.Get("Retry-After")) // without one: at once
			time.Sleep(time.Duration(seconds) * time.Second)
			return false
		}
		var answer struct {
			Token string `json:"token"`
		}
		err = json.NewDecoder(response.Body).Decode(&answer)
		token = answer.Token
		return err == nil && token != ""
	}) {
		t.Fatalf("the handshake is answered with %d", status)
	}
	return token
}

func credential(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

// asBot calls a method of the Bot API at the panel, and gives the result.
func asBot(t *testing.T, env map[string]string, method string, params any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	address := env["MIKAN_BOT_API"] + "/bot" + credential(t, env["MIKAN_BOT_TOKEN_FILE"]) + "/" + method
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, address, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s: no request", method) // the error has the token in it
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s: the panel does not answer", method)
	}
	defer response.Body.Close()
	got, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("%s: the answer is cut", method)
	}
	var answer struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	readJSON(t, got, &answer)
	if !answer.OK {
		t.Fatalf("%s: %d %s", method, response.StatusCode, answer.Description)
	}
	return answer.Result
}

// The panel gives a bot of any kind the outcome of a code and never the address of the subscription: what it
// sends with a placeholder comes to the subscriber whole, and back to the bot as it was written.
func TestOwnBotSeesNoAddress(t *testing.T) {
	env := ownBot(t)
	s, start := newLink(t)
	s.says(t, start)
	var updates []struct {
		ID      int64 `json:"update_id"`
		Message struct {
			Text string `json:"text"`
			Chat struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
		Mikan struct {
			Link struct {
				Result string `json:"result"`
				User   int64  `json:"user"`
			} `json:"link"`
		} `json:"mikan"`
	}
	readJSON(t, asBot(t, env, "getUpdates", map[string]any{"timeout": 25}), &updates)
	if len(updates) != 1 || updates[0].Message.Chat.ID != s.id || updates[0].Message.Text != "/start" ||
		updates[0].Mikan.Link.Result != "linked" || updates[0].Mikan.Link.User != s.user {
		t.Fatalf("the code comes to the bot as %+v", updates)
	}
	asBot(t, env, "getUpdates", map[string]any{"offset": updates[0].ID + 1, "timeout": 0})

	placeholder := "{{mikan:sub_link:" + strings.TrimPrefix(s.data(""), ":") + "}}"
	back := string(asBot(t, env, "sendMessage", map[string]any{"chat_id": s.id, "text": placeholder}))
	s.next(t, "the address", func(m message) bool { return m.Text == s.url })
	if !strings.Contains(back, placeholder) || strings.Contains(back, s.url) {
		t.Error("the answer to the bot does not have the placeholder in place of the address")
	}
}

// The programs of own-bot.mdx to the letter, each in place of the one before.
func TestOwnBotFrameworks(t *testing.T) {
	env := ownBot(t)
	for _, bot := range []struct{ framework, program, file string }{
		{"aiogram", "venv/bin/python", "aiogram_bot.py"},
		{"python-telegram-bot", "venv/bin/python", "ptb_bot.py"},
		{"grammY", "node", "grammy_bot.ts"},
	} {
		t.Run(bot.framework, func(t *testing.T) {
			begin(t, env, "own-bot", bot.program, bot.file)
			guest := newPerson()
			guest.says(t, "/start")
			guest.next(t, "the answer of the bot", saying("Привет из своего бота"))
		})
	}
}
