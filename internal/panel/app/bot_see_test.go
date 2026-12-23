package app

import (
	"encoding/json"
	"strings"
	"testing"

	"mikan/test/fakes/telegram"
)

// A call that a subscriber would see otherwise than the bot's usual one is another one to the scenarios.
func TestBotSeeLosesNothing(t *testing.T) {
	const (
		head     = `{"chat_id":555,"text":"x","entities":[{"type":"bold","offset":0,"length":1}],`
		noLink   = `"link_preview_options":{"is_disabled":true},`
		silent   = `"disable_notification":true,`
		keyboard = `"inline_keyboard":[[{"text":"b","callback_data":"m"}]]`
		markup   = `"reply_markup":{` + keyboard + `}}`
	)
	p := &play{botWorld: &botWorld{harness: &harness{t: t}, world: worldFile{SubBase: "https://sub.example.com", Accounts: map[string]worldAccount{"anna": {ID: 555}}}}}
	seenAs := func(method, body string) string {
		t.Helper()
		c := telegram.Call{Method: method}
		p.must(json.Unmarshal([]byte(body), &c.Body))
		raw, err := json.Marshal(p.see(c, nil))
		p.must(err)
		return string(raw)
	}
	for _, method := range []string{"sendMessage", "editMessageText"} {
		want := `{"method":"` + method + `","chat":"anna","text":"\u003cb\u003ex\u003c/b\u003e","keyboard":[[{"callback_data":"m","text":"b"}]],"silent":true}`
		if got := seenAs(method, head+noLink+silent+markup); got != want {
			t.Fatalf("the usual %s:\n got %s\nwant %s", method, got, want)
		}
		if got := seenAs(method, head+silent+markup); !strings.Contains(got, `"other":{"link_preview_options":null}`) {
			t.Errorf("%s with a link preview by default: %s", method, got)
		}
	}
	for what, tc := range map[string]struct{ body, other string }{
		"a link preview turned on":       {head + silent + `"link_preview_options":{"is_disabled":false},` + markup, `{"link_preview_options":{"is_disabled":false}}`},
		"a sound asked for":              {head + noLink + `"disable_notification":false,` + markup, `{"disable_notification":false}`},
		"a keyboard under the field":     {head + noLink + silent + `"reply_markup":{` + keyboard + `,"keyboard":[[{"text":"k"}]]}}`, `{"reply_markup":{"keyboard":[[{"text":"k"}]]}}`},
		"a keyboard taken away":          {head + noLink + silent + `"reply_markup":{"remove_keyboard":true}}`, `{"reply_markup":{"remove_keyboard":true}}`},
		"a markup that is not an object": {head + noLink + silent + `"reply_markup":"x"}`, `{"reply_markup":"x"}`},
		"rows that are not rows":         {head + noLink + silent + `"reply_markup":{"inline_keyboard":"x"}}`, `{"reply_markup":{"inline_keyboard":"x"}}`},
	} {
		if got := seenAs("sendMessage", tc.body); !strings.Contains(got, `"other":`+tc.other) {
			t.Errorf("%s: want other %s in %s", what, tc.other, got)
		}
	}
}
