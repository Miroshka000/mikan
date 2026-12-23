package rules_test

import (
	"maps"
	"slices"
	"testing"

	"mikan/internal/panel/addons/bot/rules"
	addonspec "mikan/spec/addons"
)

// Every parameter of every method of the contract has its rule here, and nothing else is let
// through.
func TestMethodsAreTheContracts(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	bm := c.BotMethods
	if got, want := slices.Sorted(maps.Keys(rules.Methods)), slices.Sorted(slices.Values(bm.Methods.Keys)); !slices.Equal(got, want) {
		t.Fatalf("methods %v, want %v", got, want)
	}
	for name, m := range rules.Methods {
		params, err := bm.ParamsOf(bm.Methods.Items[name])
		if err != nil {
			t.Fatal(err)
		}
		for param, rule := range params {
			if got, want := string(m.Params[param].Kind), bm.Rules.Items[rule].Kind; got == "" || got != want {
				t.Errorf("%s.%s: kind %q, want %q", name, param, got, want)
			}
		}
		if len(m.Params) != len(params) {
			t.Errorf("%s: %d parameters, want %d", name, len(m.Params), len(params))
		}
		if rules.Never[name] != "" {
			t.Errorf("%s is in Never too", name)
		}
	}
}

// What the proxy's defence rests on (§8.2, §8.3): one of these lost in an edit of the contract
// would open a way round it.
func TestDefences(t *testing.T) {
	inline, reply := rules.Buttons["inline_keyboard"], rules.Buttons["keyboard"]
	markup := rules.Methods["sendMessage"].Params["reply_markup"]
	for what, ok := range map[string]bool{
		"paid broadcasts are closed":                 rules.Denied["allow_paid_broadcast"] != "",
		"login_url is closed":                        inline.Denied["login_url"] != "",
		"a phone is not asked for":                   reply.Denied["request_contact"] != "",
		"a press of the panel's own is not forged":   inline.Fields["callback_data"].DenyPrefix == "~",
		"copy_text takes no foreign address":         inline.Fields["copy_text"].Fields["text"].Links,
		"no Mini App in a granted chat":              len(inline.Granted) > 0 && !slices.Contains(inline.Granted, "web_app"), // none listed is all of them
		"buttons alone in a granted chat":            slices.Equal(markup.Granted, []string{"inline_keyboard"}),
		"a Mini App opens by a placeholder alone":    inline.Fields["web_app"].Fields["url"].Kind == rules.KindPlaceholder,
		"no reply to another chat":                   rules.Methods["sendMessage"].Params["reply_parameters"].Denied["chat_id"] != "",
		"incoming messages are not edited":           !slices.Contains(rules.Methods["editMessageText"].Params["message_id"].Ledger[rules.Contacts], rules.Incoming),
		"granted chats keep others' messages":        !slices.Contains(rules.Methods["deleteMessage"].Params["message_id"].Ledger[rules.Granted], rules.Incoming),
		"an anchor of the Mini App":                  rules.Placeholders["mini_app"].Anchor.MatchString("promocodes"),
		"an anchor carries no data of an account":    !rules.Placeholders["mini_app"].Anchor.MatchString("promocodes?tgWebAppData=x"),
		"an anchor ends where it ends":               !rules.Placeholders["mini_app"].Anchor.MatchString("promocodes\n"),
		"pages of addons in the Mini App come later": rules.Placeholders["miniapp"].Phase == 2,
	} {
		if !ok {
			t.Errorf("not so any more: %s", what)
		}
	}
}
