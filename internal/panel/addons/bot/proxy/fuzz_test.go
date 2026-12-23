package proxy_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"mikan/internal/panel/addons/bot/proxy"
	"mikan/internal/tgtext"
)

// Whatever a call is, what goes out of it has no foreign address, no press of the panel's own, no
// parse mode and no placeholder that was not read.
func FuzzCall(f *testing.F) {
	for _, body := range []string{
		`{"chat_id":500,"text":"<b>{{mikan:sub_link}}</b> https://ok.example/x","parse_mode":"HTML"}`,
		`{"chat_id":500,"text":"*ivan\\.ru* {{mikan:happ_link:8}}","parse_mode":"MarkdownV2","reply_markup":"{\"inline_keyboard\":[]}"}`,
		`{"chat_id":500,"text":"evil.example","entities":[{"type":"text_link","offset":0,"length":4,"url":"https://ok.example/"},{"type":"code","offset":5,"length":2}]}`,
		`{"chat_id":500,"text":"a","reply_markup":{"inline_keyboard":[[{"text":"a","url":"{{mikan:import:happ}}"},{"text":"b","copy_text":{"text":"vless://evil.example"}},{"text":"c","callback_data":"~0:y"}]]}}`,
		`{"chat_id":-100500,"text":"tg://user?id=501","link_preview_options":{"url":"https://ok.example/"},"reply_parameters":{"message_id":5}}`,
	} {
		f.Add(body)
	}
	p := parser(f)
	f.Fuzz(func(t *testing.T, body string) {
		got, err := send(t, p, "sendMessage", post(jsonBody, body))
		if err != nil {
			var r *proxy.Refusal
			if !errors.As(err, &r) {
				t.Fatalf("%q: %v", body, err)
			}
			return
		}
		if _, ok := got.fields["parse_mode"]; ok {
			t.Errorf("%q: the parse mode went along", body)
		}
		text := tgtext.Text{Plain: got.fields["text"]}
		if raw := got.fields["entities"]; raw != "" {
			if err := json.Unmarshal([]byte(raw), &text.Entities); err != nil {
				t.Fatal(err)
			}
		}
		checkText(t, body, text)
		var markup struct {
			Rows [][]struct {
				URL      string `json:"url"`
				Callback string `json:"callback_data"`
				Copy     struct {
					Text string `json:"text"`
				} `json:"copy_text"`
			} `json:"inline_keyboard"`
		}
		if raw := got.fields["reply_markup"]; raw != "" && json.Unmarshal([]byte(raw), &markup) != nil {
			return // the keyboard of another kind has no addresses
		}
		for _, row := range markup.Rows {
			for _, b := range row {
				if b.URL != "" && !ours(b.URL) || strings.HasPrefix(b.Callback, "~") {
					t.Errorf("%q: a button %+v", body, b)
				}
				for _, l := range tgtext.Links(tgtext.Text{Plain: b.Copy.Text}) {
					if l.Kind == tgtext.LinkScheme && !ours(l.URL) {
						t.Errorf("%q: a button copies %q", body, l.URL)
					}
				}
			}
		}
	})
}

// ours: an address the policy of the tests lets in, or a value of a placeholder.
func ours(address string) bool {
	return address == "ok.example" || address == "tg://user?id=500" || strings.HasPrefix(address, "https://ok.example/") ||
		strings.HasPrefix(address, base+"/") || strings.HasPrefix(address, "happ://crypt5/")
}

func checkText(t *testing.T, body string, text tgtext.Text) {
	t.Helper()
	for _, l := range tgtext.Links(text) {
		if !ours(l.URL) {
			t.Errorf("%q: %s %q goes out", body, l.Kind, l.URL)
		}
	}
	if strings.Contains(text.Plain, "{{mikan:") {
		t.Errorf("%q: a placeholder goes out", body)
	}
}
