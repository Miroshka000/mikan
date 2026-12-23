package main

import (
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// editBotRule changes the rule called name; one that is not there means the test is out of date.
func editBotRule(t *testing.T, c *addonspec.Contract, name string, edit func(*addonspec.BotRule)) {
	t.Helper()
	r, ok := c.BotMethods.Rules.Get(name)
	if !ok {
		t.Fatalf("no rule %s; pick another for this test", name)
	}
	edit(&r)
	c.BotMethods.Rules.Items[name] = r
}

func botField(name string) addonspec.BotRule { return addonspec.BotRule{Name: name} }

// The proxy checks a call by these tables alone, so what it would not know how to check stops the
// generator instead of being passed over.
func TestBotRulesRefuse(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*testing.T, *addonspec.Contract)
		want string
	}{
		{"an unknown kind", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "effect", func(r *addonspec.BotRule) { r.Kind = "magic" })
		}, `rules.effect: kind "magic"`},
		{"no kind", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "effect", func(r *addonspec.BotRule) { r.Kind = "" })
		}, `kind ""`},
		{"an attribute the kind does not look at", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "plain", func(r *addonspec.BotRule) { r.Links = true })
		}, "links means nothing for a rule of kind plain"},
		{"a text whose links are not checked", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "text", func(r *addonspec.BotRule) { r.Links = false })
		}, "kind text without links"},
		{"a message of nobody's", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "own_message", func(r *addonspec.BotRule) { r.Ledger = addonspec.Ordered[[]string]{} })
		}, "kind message without ledger"},
		{"an object of any fields", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "web_app", func(r *addonspec.BotRule) { r.Fields = addonspec.Ordered[addonspec.BotRule]{} })
		}, "kind object without fields"},
		{"a field by a rule that is not there", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "reply", func(r *addonspec.BotRule) { r.Fields.Items["message_id"] = botField("any_message") })
		}, `fields.message_id: no rule "any_message"`},
		{"a parameter by a rule that is not there", func(_ *testing.T, c *addonspec.Contract) {
			c.BotMethods.Methods.Items["getFile"].Params.Items["file_id"] = "any_file"
		}, `methods.getFile: file_id: no rule "any_file"`},
		{"a rule that holds itself", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "web_app", func(r *addonspec.BotRule) { r.Fields.Items["url"] = botField("web_app") })
		}, "the rule web_app holds itself"},
		{"a rule nobody uses", func(_ *testing.T, c *addonspec.Contract) {
			c.BotMethods.Rules.Keys = append(c.BotMethods.Rules.Keys, "spare")
			c.BotMethods.Rules.Items["spare"] = addonspec.BotRule{Kind: "flag", Type: "boolean"}
		}, "the rule spare is not used"},
		{"an unknown placeholder", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "caption", func(r *addonspec.BotRule) { r.Placeholders = []string{"sub_token"} })
		}, `no placeholder "sub_token"`},
		{"an anchor that lets more through", func(_ *testing.T, c *addonspec.Contract) {
			p := c.BotMethods.Placeholders.Items.Items["mini_app"]
			p.Anchor = "[a-z]+"
			c.BotMethods.Placeholders.Items.Items["mini_app"] = p
		}, "not held at both ends"},
		{"a field both open and closed", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "inline_button", func(r *addonspec.BotRule) { r.Fields.Items["pay"] = botField("flag") })
		}, "the field pay is both in fields and in denied"},
		{"a granted field that is not there", func(t *testing.T, c *addonspec.Contract) {
			editBotRule(t, c, "inline_button", func(r *addonspec.BotRule) { r.Granted = []string{"phone"} })
		}, `granted: no field or type "phone"`},
		{"a method both open and closed", func(_ *testing.T, c *addonspec.Contract) {
			g := c.BotMethods.Never.Items["payments"]
			g.Methods = append(g.Methods, "sendMessage")
			c.BotMethods.Never.Items["payments"] = g
		}, "sendMessage is both in methods and in never.payments"},
		{"an open parameter that is closed everywhere", func(_ *testing.T, c *addonspec.Contract) {
			params := c.BotMethods.Methods.Items["getChat"].Params
			params.Keys = append(params.Keys, "business_connection_id")
			params.Items["business_connection_id"] = "plain"
			m := c.BotMethods.Methods.Items["getChat"]
			m.Params = params
			c.BotMethods.Methods.Items["getChat"] = m
		}, "business_connection_id is in denied_params"},
		{"limits that part", func(_ *testing.T, c *addonspec.Contract) { c.BotMethods.Limits.CopyTextMax = 512 }, "limits.copy_text_max is 512"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := addonspec.Load()
			if err != nil {
				t.Fatal(err)
			}
			tc.edit(t, c)
			if _, err := renderBotRules(c); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}
