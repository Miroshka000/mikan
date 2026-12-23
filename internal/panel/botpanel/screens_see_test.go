package botpanel

import (
	"encoding/json"
	"strings"
	"testing"

	"mikan/test/fakes/telegram"
)

// seenAs is the snapshot of a call given as the JSON of its parameters.
func seenAs(t *testing.T, method, body string) string {
	t.Helper()
	s := &stage{t: t, world: worldFile{SubBase: "https://sub.example.com", Accounts: map[string]worldAccount{"anna": {ID: 555}}}}
	c := telegram.Call{Method: method}
	if err := json.Unmarshal([]byte(body), &c.Body); err != nil {
		t.Fatal(err)
	}
	seen, err := s.see(c, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(seen)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A call that a subscriber would see otherwise than the bot's usual one has another snapshot.
func TestSeeLosesNothing(t *testing.T) {
	const (
		head     = `{"chat_id":555,"text":"<b>x</b>","parse_mode":"HTML",`
		noLink   = `"link_preview_options":{"is_disabled":true},`
		silent   = `"disable_notification":true,`
		keyboard = `"inline_keyboard":[[{"text":"b","callback_data":"m"}]]`
		usual    = head + noLink + silent + `"reply_markup":{` + keyboard + `}}`
	)
	for _, method := range []string{"sendMessage", "editMessageText"} {
		want := `{"method":"` + method + `","chat":"anna","text":"\u003cb\u003ex\u003c/b\u003e","keyboard":[[{"callback_data":"m","text":"b"}]],"silent":true}`
		if got := seenAs(t, method, usual); got != want {
			t.Fatalf("the usual %s:\n got %s\nwant %s", method, got, want)
		}
	}
	for what, tc := range map[string]struct{ body, other string }{
		"a link preview by default":      {head + silent + `"reply_markup":{` + keyboard + `}}`, `{"link_preview_options":null}`},
		"a link preview turned on":       {head + silent + `"link_preview_options":{"is_disabled":false},"reply_markup":{` + keyboard + `}}`, `{"link_preview_options":{"is_disabled":false}}`},
		"a sound asked for":              {head + noLink + `"disable_notification":false,"reply_markup":{` + keyboard + `}}`, `{"disable_notification":false}`},
		"a keyboard under the field":     {head + noLink + silent + `"reply_markup":{` + keyboard + `,"keyboard":[[{"text":"k"}]]}}`, `{"reply_markup":{"keyboard":[[{"text":"k"}]]}}`},
		"a keyboard taken away":          {head + noLink + silent + `"reply_markup":{"remove_keyboard":true}}`, `{"reply_markup":{"remove_keyboard":true}}`},
		"a markup that is not an object": {head + noLink + silent + `"reply_markup":"x"}`, `{"reply_markup":"x"}`},
		"rows that are not rows":         {head + noLink + silent + `"reply_markup":{"inline_keyboard":"x"}}`, `{"reply_markup":{"inline_keyboard":"x"}}`},
	} {
		if got := seenAs(t, "sendMessage", tc.body); !strings.Contains(got, `"other":`+tc.other) {
			t.Errorf("%s: want other %s in %s", what, tc.other, got)
		}
	}
}

// An invoice's number changes from run to run, whose it is does not.
func TestSeeNamesThePaymentAdapter(t *testing.T) {
	for link, want := range map[string]string{
		payHost + "yookassa-12": "{{pay_url:yookassa}}",
		payHost + "platega-3":   "{{pay_url:platega}}",
		starsLink + "7":         "{{pay_url:stars}}",
	} {
		got := seenAs(t, "editMessageReplyMarkup", `{"reply_markup":{"inline_keyboard":[[{"url":"`+link+`"}]]}}`)
		if !strings.Contains(got, `"keyboard":[[{"url":"`+want+`"}]]`) {
			t.Errorf("%s: want %s in %s", link, want, got)
		}
	}
}
