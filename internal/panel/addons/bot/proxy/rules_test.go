package proxy_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/proxy"
	"mikan/internal/panel/addons/bot/rules"
)

// sample is a value the rule takes. form is the one of an object with several; "" takes the first.
func sample(t *testing.T, rule rules.Param, form string) any {
	t.Helper()
	switch rule.Kind {
	case rules.KindFlag:
		return true
	case rules.KindPlain, rules.KindSaid, rules.KindText:
		return "hi"
	case rules.KindInteger, rules.KindThread, rules.KindMessage:
		return 7
	case rules.KindChat:
		return owner
	case rules.KindString:
		if len(rule.Enum) > 0 {
			return rule.Enum[0]
		}
		return "5"
	case rules.KindCallbackQuery, rules.KindFileID:
		return "123"
	case rules.KindEntities:
		return []any{}
	case rules.KindLink:
		return "https://ok.example/a"
	case rules.KindBotLink:
		return bot
	case rules.KindPlaceholder:
		return "{{mikan:" + rule.Whole[0] + "}}"
	case rules.KindMedia:
		if slices.Contains(rule.Accepts, rules.MediaFileID) {
			return "AgAC"
		}
		return "https://ok.example/a.jpg"
	case rules.KindArray:
		items := make([]any, max(rule.Min, 1))
		for i := range items {
			items[i] = sample(t, *rule.Items, form)
		}
		return items
	case rules.KindRows:
		return []any{[]any{sample(t, *rule.Items, form)}}
	case rules.KindObject:
		return sampleFields(t, rule.Fields, form)
	case rules.KindVariant, rules.KindMarkup:
		if _, ok := rule.Types[form]; !ok {
			form = slices.Sorted(maps.Keys(rule.Types))[0]
		}
		out := sampleFields(t, rule.Types[form].Fields, "")
		if rule.Kind == rules.KindVariant {
			out["type"] = form
		}
		return out
	}
	t.Fatalf("no sample of the kind %q", rule.Kind)
	return nil
}

func sampleFields(t *testing.T, fields map[string]rules.Param, form string) map[string]any {
	t.Helper()
	out := map[string]any{}
	for name, rule := range fields {
		out[name] = sample(t, rule, form)
	}
	return out
}

// forms are the forms of the parameters of a method, "" when all have one.
func forms(m rules.Method) []string {
	out := []string{""}
	for _, rule := range m.Params {
		out = slices.AppendSeq(out, maps.Keys(rule.Types))
		if rule.Items != nil {
			out = slices.AppendSeq(out, maps.Keys(rule.Items.Types))
		}
	}
	return out
}

// Every parameter of the contract, in every form of it, goes through, and nothing is lost on the way.
func TestEveryParameterOfEveryMethod(t *testing.T) {
	p := parser(t)
	for method, rule := range rules.Methods {
		for _, form := range forms(rule) {
			call := sampleFields(t, rule.Params, form)
			got, err := send(t, p, method, post(jsonBody, string(must(json.Marshal(call)))))
			if err != nil {
				t.Errorf("%s %s: %v", method, form, err)
				continue
			}
			for name, param := range rule.Params {
				// The entities are of the parse mode, and "hi" has none.
				if name != "parse_mode" && param.Kind != rules.KindEntities && got.fields[name] == "" {
					t.Errorf("%s %s: %s is lost", method, form, name)
				}
			}
		}
	}
}

// What the contract does not name, or names as closed, is refused in every method.
func TestParametersOutOfTheContract(t *testing.T) {
	p := parser(t)
	every := map[string]bool{"something": true, "Text": true}
	for _, m := range rules.Methods {
		for name := range m.Params {
			every[name] = true
		}
	}
	for name := range rules.Denied {
		every[name] = true
	}
	for method, rule := range rules.Methods {
		chat := ""
		if _, ok := rule.Params["chat_id"]; ok {
			chat = `"chat_id":500,`
		}
		for name := range every {
			if _, ok := rule.Params[name]; ok {
				continue
			}
			for _, value := range []string{"true", "false"} {
				_, err := send(t, p, method, post(jsonBody, fmt.Sprintf(`{%s%q:%s}`, chat, name, value)))
				refused(t, method, err, http.StatusForbidden, addonauth.CodeBotMethodDenied, name)
			}
		}
	}
	for method := range rules.Never {
		_, err := send(t, p, method, post(jsonBody, `{}`))
		refused(t, method, err, http.StatusForbidden, addonauth.CodeBotMethodDenied, method)
	}
}

func TestClosedFieldsOfButtons(t *testing.T) {
	p := parser(t)
	for keyboard, button := range rules.Buttons {
		for _, field := range append(slices.Sorted(maps.Keys(button.Denied)), "something") {
			markup := fmt.Sprintf(`{%q:[[{"text":"a",%q:{"url":%q}}]]}`, keyboard, field, base+"/tg")
			_, err := send(t, p, "sendMessage", post(jsonBody, `{"chat_id":500,"text":"a","reply_markup":`+markup+`}`))
			refused(t, keyboard+"."+field, err, http.StatusForbidden, addonauth.CodeBotMethodDenied, field)
		}
	}
}

// The colour of a button is one of Telegram's three and goes on as it came, in a granted chat too.
func TestStylesOfButtons(t *testing.T) {
	const oneOf = "it is one of primary, success, danger"
	p := parser(t)
	for _, c := range []struct {
		style  string // as JSON
		status int    // 0 when it goes through
		code   addonauth.Code
		hint   string
	}{
		{style: `"primary"`},
		{style: `"success"`},
		{style: `"danger"`},
		{`"secondary"`, http.StatusForbidden, addonauth.CodeBotMethodDenied, oneOf},
		{`"Primary"`, http.StatusForbidden, addonauth.CodeBotMethodDenied, oneOf},
		{`""`, http.StatusForbidden, addonauth.CodeBotMethodDenied, oneOf},
		{`1`, http.StatusForbidden, addonauth.CodeBotMethodDenied, oneOf},
		{`true`, http.StatusBadRequest, "", "style must be a string"},
		{`["primary"]`, http.StatusBadRequest, "", "style must be a string"},
	} {
		for _, to := range []struct {
			keyboard string
			chat     int64
		}{{"inline_keyboard", owner}, {"inline_keyboard", -100500}, {"keyboard", owner}} {
			name := fmt.Sprintf("%s in %s of %d", c.style, to.keyboard, to.chat)
			markup := fmt.Sprintf(`{%q:[[{"style":%s,"text":"a"}]]}`, to.keyboard, c.style)
			got, err := send(t, p, "sendMessage", post(jsonBody, fmt.Sprintf(`{"chat_id":%d,"text":"a","reply_markup":%s}`, to.chat, markup)))
			switch {
			case c.status != 0:
				refused(t, name, err, c.status, c.code, c.hint)
			case err != nil:
				t.Errorf("%s: %v", name, err)
			case markupOf(t, got.fields["reply_markup"]) != markupOf(t, markup):
				t.Errorf("%s: Telegram gets %s", name, got.fields["reply_markup"])
			}
		}
	}
}

func TestRules(t *testing.T) {
	const (
		method      = addonauth.CodeBotMethodDenied
		chat        = addonauth.CodeChatDenied
		placeholder = addonauth.CodePlaceholderDenied
		link        = addonauth.CodeLinkHostDenied
		long        = addonauth.CodeMessageTooLong
		none        = addonauth.Code("") // it goes through
		telegram    = addonauth.Code("400")
	)
	button := func(fields string) string {
		return `{"chat_id":500,"text":"a","reply_markup":{"inline_keyboard":[[{"text":"a",` + fields + `}]]}}`
	}
	text := func(s string) string {
		return `{"chat_id":500,"parse_mode":"HTML","text":` + string(must(json.Marshal(s))) + `}`
	}
	photo := `{"type":"photo","media":"AgAC"}`
	album := func(items ...string) string { return `{"chat_id":500,"media":[` + strings.Join(items, ",") + `]}` }

	p := parser(t)
	for _, c := range []struct {
		name, method, body string
		want               addonauth.Code
	}{
		{"a chat by its name", "sendMessage", `{"chat_id":"@acme","text":"a"}`, chat},
		{"a chat by no number", "sendMessage", `{"chat_id":5e2,"text":"a"}`, chat},
		{"no chat", "sendMessage", `{"text":"a"}`, telegram},
		{"a group for a method of private chats", "getChat", `{"chat_id":-100500}`, chat},
		{"a group", "sendMessage", `{"chat_id":-100500,"text":"a"}`, none},

		{"a press of the panel's own", "sendMessage", button(`"callback_data":"~0:y"`), method},
		{"64 bytes of a press", "sendMessage", button(`"callback_data":"` + strings.Repeat("я", 32) + `"`), none},
		{"65 bytes of a press", "sendMessage", button(`"callback_data":"` + strings.Repeat("я", 32) + `a"`), method},
		{"the Mini App by an address", "sendMessage", button(`"web_app":{"url":"` + base + `/tg"}`), method},
		{"the Mini App", "sendMessage", button(`"web_app":{"url":"{{mikan:mini_app#promocodes}}"}`), none},
		{"the Mini App with an account in its anchor", "sendMessage", button(`"web_app":{"url":"{{mikan:mini_app#a?tgWebAppData=x}}"}`), placeholder},
		{"the menu by an address", "setChatMenuButton", `{"menu_button":{"type":"web_app","text":"a","web_app":{"url":"https://ok.example/"}}}`, method},
		{"a button to a foreign address", "sendMessage", button(`"url":"https://evil.example/"`), link},
		{"a button with a subscription", "sendMessage", button(`"url":"{{mikan:import:happ}}"`), none},
		{"a button with a subscription in an address", "sendMessage", button(`"url":"https://ok.example/?{{mikan:sub_link}}"`), placeholder},
		{"a placeholder for the text of a button", "sendMessage", button(`"callback_data":"{{mikan:sub_link}}"`), placeholder},
		{"copy a subscription", "sendMessage", button(`"copy_text":{"text":"{{mikan:sub_link}}"}`), none},
		{"copy a subscription and a foreign address", "sendMessage", button(`"copy_text":{"text":"{{mikan:sub_link}} vless://x@evil.example"}`), link},
		{"copy more than 256 characters", "sendMessage", button(`"copy_text":{"text":"` + strings.Repeat("a", 250) + ` {{mikan:sub_link}}"}`), long},
		{"two keyboards", "sendMessage", `{"chat_id":500,"text":"a","reply_markup":{"inline_keyboard":[],"remove_keyboard":true}}`, method},
		{"a reply button that is a string", "sendMessage", `{"chat_id":500,"text":"a","reply_markup":{"keyboard":[["a",{"text":"b"}]]}}`, none},
		{"a reply button with an address", "sendMessage", `{"chat_id":500,"text":"a","reply_markup":{"keyboard":[["https://evil.example/login"]]}}`, link},
		{"a reply button with an address without a scheme", "sendMessage", `{"chat_id":500,"text":"a","reply_markup":{"keyboard":[[{"text":"evil.com/login"}]]}}`, link},
		{"a reply button with an account", "sendMessage", `{"chat_id":500,"text":"a","reply_markup":{"keyboard":[["Ask @evil_account"]]}}`, link},
		{"a reply button with an address of the addon's", "sendMessage", `{"chat_id":500,"text":"a","reply_markup":{"keyboard":[["https://ok.example/x"]]}}`, none},
		{"an inline button that is a string", "sendMessage", `{"chat_id":500,"text":"a","reply_markup":{"inline_keyboard":[["a"]]}}`, telegram},

		{"a reply keyboard in a group", "sendMessage", `{"chat_id":-100500,"text":"a","reply_markup":{"keyboard":[["a"]]}}`, method},
		{"the Mini App in a group", "sendMessage", `{"chat_id":-100500,"text":"a","reply_markup":{"inline_keyboard":[[{"text":"a","web_app":{"url":"{{mikan:mini_app}}"}}]]}}`, method},
		{"a subscription in a group", "sendMessage", `{"chat_id":-100500,"text":"{{mikan:sub_link}}"}`, placeholder},

		{"a reply", "sendMessage", `{"chat_id":500,"text":"a","reply_parameters":{"message_id":5}}`, none},
		{"a reply to another chat", "sendMessage", `{"chat_id":500,"text":"a","reply_parameters":{"message_id":5,"chat_id":501}}`, method},
		{"a quote", "sendMessage", `{"chat_id":500,"text":"a","reply_parameters":{"message_id":5,"quote":"h"}}`, method},
		{"the position of a quote", "sendMessage", `{"chat_id":500,"text":"a","reply_parameters":{"message_id":5,"quote_position":1}}`, method},
		{"unpin the last message, whoever's", "unpinChatMessage", `{"chat_id":500}`, telegram},

		{"an album of one", "sendMediaGroup", album(photo), method},
		{"an album of eleven", "sendMediaGroup", album(slices.Repeat([]string{photo}, 11)...), method},
		{"a foreign address in an album", "sendMediaGroup", album(photo, `{"type":"photo","media":"https://evil.example/a.png"}`), link},
		{"a foreign preview of a video", "sendMediaGroup", album(photo, `{"type":"video","media":"AgAC","thumbnail":"https://evil.example/a.png"}`), link},
		{"a foreign cover", "sendVideo", `{"chat_id":500,"video":"AgAC","cover":"https://evil.example/a.png"}`, link},
		{"an address without a scheme for a file", "sendPhoto", `{"chat_id":500,"photo":"evil.example/a.png"}`, link},
		{"a file on the disk of Telegram's server", "sendDocument", `{"chat_id":500,"document":"file:///etc/passwd"}`, link},
		{"a QR code for a document", "sendDocument", `{"chat_id":500,"document":"{{mikan:sub_qr}}"}`, placeholder},
		{"an unknown kind of media", "editMessageMedia", `{"chat_id":500,"message_id":5,"media":{"type":"paid","media":"AgAC"}}`, method},
		{"an address for getFile", "getFile", `{"file_id":"evil.example/a"}`, telegram},
		{"a foreign page of the preview", "sendMessage", `{"chat_id":500,"text":"a","link_preview_options":{"url":"https://evil.example/"}}`, link},

		{"the commands of one chat", "setMyCommands", `{"commands":[],"scope":{"type":"chat","chat_id":500}}`, method},
		{"the commands of all private chats", "setMyCommands", `{"commands":[],"scope":{"type":"all_private_chats"}}`, method},
		{"the commands of all", "setMyCommands", `{"commands":[{"command":"start","description":"a"}],"scope":{"type":"default"}}`, none},
		{"an answer that opens a page", "answerCallbackQuery", `{"callback_query_id":"1","url":"https://ok.example/"}`, link},

		{"a foreign link", "sendMessage", text(`<a href="https://evil.example/">a</a>`), link},
		{"a foreign host behind the code an address goes on in", "sendMessage", text(`<b>!</b> https<code>://OK.example</code>@evil.example/x`), link},
		{"an account behind such a code", "sendMessage", text(`https<code>://OK.example/tg#promocodes</code>&amp;tgWebAppData=x`), link},
		{"a name in such a code", "sendMessage", text(`1.https<code>://OK.example/@evil_bot</code>`), link},
		{"an app's link in the path of an address", "sendMessage", text(`1.https://ok.example/x?tg://resolve?domain=evil_bot`), link},
		{"copy an address and what a program reads on", "sendMessage", button(`"copy_text":{"text":"https://ok.example/x\u200b@evil.example/x"}`), link},
		{"copy an address with a control character", "sendMessage", button(`"copy_text":{"text":"https://OK.example\u007f@evil.example/x"}`), link},
		{"copy an address with an account behind a bracket", "sendMessage", button(`"copy_text":{"text":"https://ok.example/tg#promocodes)&tgWebAppData=x"}`), link},
		{"a foreign address in code", "sendMessage", text(`<code>vless://x@evil.example</code>`), link},
		{"another's account", "sendMessage", text(`<a href="tg://user?id=501">a</a>`), link},
		{"the recipient's account", "sendMessage", text(`<a href="tg://user?id=500">a</a>`), none},
		{"a subscription alone in code", "sendMessage", text(`<code>{{mikan:sub_link}}</code>.`), none},
		{"a subscription beside a foreign address", "sendMessage", text(`{{mikan:sub_link}} https://evil.example/`), link},
		{"a subscription in an address", "sendMessage", text(`<a href="https://ok.example/{{mikan:sub_link}}">a</a>`), placeholder},
		{"another's subscription", "sendMessage", text(`{{mikan:sub_link:1042}}`), placeholder},
		{"a placeholder there is none of", "sendMessage", text(`{{mikan:token}}`), placeholder},
		{"a markup that is not closed", "sendMessage", text(`<b>a`), telegram},
		{"an unknown parse mode", "sendMessage", `{"chat_id":500,"text":"a","parse_mode":"XML"}`, telegram},
		{"more than 4096 characters", "sendMessage", text(strings.Repeat("a", 4080) + ` {{mikan:sub_link}}`), long},
		{"more than is read", "sendMessage", text(strings.Repeat("a", 17<<10)), long},
		{"a foreign link in the entities", "sendMessage", `{"chat_id":500,"text":"a","entities":[{"type":"text_link","offset":0,"length":1,"url":"https://evil.example/"}]}`, link},
		{"an unknown field of an entity", "sendMessage", `{"chat_id":500,"text":"a","entities":[{"type":"bold","offset":0,"length":1,"href":"x"}]}`, method},
		{"an unknown entity", "sendMessage", `{"chat_id":500,"text":"a","entities":[{"type":"button","offset":0,"length":1}]}`, telegram},
		{"a foreign link in a caption of an album", "sendMediaGroup", album(photo, `{"type":"photo","media":"AgAC","caption":"https://evil.example/"}`), link},
	} {
		_, err := send(t, p, c.method, post(jsonBody, c.body))
		switch c.want {
		case none:
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		case telegram:
			refused(t, c.name, err, http.StatusBadRequest, "", "Bad Request")
		case long:
			refused(t, c.name, err, http.StatusBadRequest, c.want, "")
		default:
			refused(t, c.name, err, http.StatusForbidden, c.want, "")
		}
	}
}

// What a person reads is what was checked: the addresses are the policy's, Telegram finds none of its
// own, and there is no parse mode.
func TestTextsGoAsEntities(t *testing.T) {
	p := parser(t)
	got, err := send(t, p, "editMessageText", post(jsonBody, `{"chat_id":500,"message_id":5,"parse_mode":"MarkdownV2",
		"text":"*ivan\\.ru* [site](https://OK.example/x) https://OK\\.example/a ok\\.example {{mikan:sub_link}}",
		"link_preview_options":{"url":"https://ok.example/x","show_above_text":true},
		"reply_markup":{"inline_keyboard":[[{"text":"a","copy_text":{"text":"ivan.ru"}},{"text":"b","url":"https://OK.example/x"}]]}}`))
	if err != nil {
		t.Fatal(err)
	}
	link := base + "/" + token("7")
	if want := "ivan.\u2060ru site https://ok.example/a ok.example " + link; got.fields["text"] != want {
		t.Errorf("text = %q, want %q", got.fields["text"], want)
	}
	if want := `[{"type":"bold","offset":0,"length":8},{"type":"text_link","offset":9,"length":4,"url":"https://ok.example/x"}]`; got.fields["entities"] != want {
		t.Errorf("entities = %s", got.fields["entities"])
	}
	if want := `{"is_disabled":true}`; got.fields["link_preview_options"] != want {
		t.Errorf("the preview of a message with a subscription: %s", got.fields["link_preview_options"])
	}
	if want := markupOf(t, `{"inline_keyboard":[[{"text":"a","copy_text":{"text":"ivan.ru"}},{"text":"b","url":"https://ok.example/x"}]]}`); markupOf(t, got.fields["reply_markup"]) != want {
		t.Errorf("reply_markup = %s", got.fields["reply_markup"])
	}
	if _, ok := got.fields["parse_mode"]; ok {
		t.Error("the parse mode went along")
	}
	if len(got.Known) != 1 || got.Known[0].Value != link || got.Known[0].Placeholder != "{{mikan:sub_link}}" {
		t.Errorf("known: %v", got.Known)
	}
}

// Entities whose text went with an address the panel wrote anew are gone from the call too.
func TestEntitiesGoneWithTheirText(t *testing.T) {
	got, err := send(t, parser(t), "sendMessage", post(jsonBody, `{"chat_id":500,"parse_mode":"HTML","text":"https<code>://OK.example/x</code>"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.fields["entities"]; ok || got.fields["text"] != "https://ok.example/x" {
		t.Errorf("text = %q, entities = %q", got.fields["text"], got.fields["entities"])
	}
}

// What the caller checks against the database, and what a call the panel answers itself asks.
func TestTargetAndParams(t *testing.T) {
	p := parser(t)
	parse := func(method, body string) *proxy.Call {
		call, err := p.Parse(iid, method, post(formBody, body))
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return call
	}
	c := parse("deleteMessages", "chat_id=500&message_ids=[5,6]")
	if len(c.Messages) != 2 || c.Messages[1].ID != 6 || !slices.Equal(c.Messages[1].Sources, []rules.Source{rules.Own, rules.Incoming}) || c.Kind != rules.Contacts || c.Makes != 0 {
		t.Errorf("deleteMessages: %+v", c.Target)
	}
	c = parse("deleteMessage", "chat_id=-100500&message_id=5")
	if len(c.Messages) != 1 || !slices.Equal(c.Messages[0].Sources, []rules.Source{rules.Own}) || c.Kind != rules.Granted {
		t.Errorf("deleteMessage in a group: %+v", c.Target)
	}
	c = parse("sendMessage", "chat_id=-100500&message_thread_id=9&text=a&reply_parameters="+`{"message_id":8}`)
	if c.Thread != 9 || len(c.Messages) != 1 || c.Messages[0].ID != 8 {
		t.Errorf("sendMessage: %+v", c.Target)
	}
	if c = parse("answerCallbackQuery", "callback_query_id=77"); c.CallbackQuery != "77" {
		t.Errorf("answerCallbackQuery: %+v", c.Target)
	}
	c = parse("getUpdates", `offset=-5&limit=1000&timeout=30&allowed_updates=["message"]`)
	if c.Params["offset"] != int64(-5) || c.Params["limit"] != int64(100) || c.Params["timeout"] != int64(30) || fmt.Sprint(c.Params["allowed_updates"]) != "[message]" {
		t.Errorf("getUpdates: %v", c.Params)
	}
	if c = parse("deleteWebhook", "drop_pending_updates=True"); c.Params["drop_pending_updates"] != true {
		t.Errorf("deleteWebhook: %v", c.Params)
	}
}
