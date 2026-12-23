package telegrambot

import (
	"slices"
	"strings"
	"testing"

	"mikan/internal/tgtext"
)

// A value of a message is read by the panel as text alone: no markup, no placeholder, no address
// with a scheme, whatever stands beside it. A bare domain is left to the panel (tgtext.Defuse).
func TestValuesStayText(t *testing.T) {
	unseen := strings.NewReplacer(wordJoiner, "", hairSpace, "")
	for name, values := range map[string][2]string{
		"placeholder":                {"{{mikan:sub_link}}", ""},
		"placeholder of two values":  {"{", "{mikan:sub_link}}"},
		"variable":                   {"{link}", "{{link}}"},
		"address":                    {"https://evil.dev", "tg://user?id=1"},
		"address of two values":      {"https:", "//evil.dev"},
		"address of two values, cut": {"https:/", "/evil.dev"},
		"address with a mark":        {"https:\u200b//evil.dev", "tg:\u2060\u200d//user?id=1"},
		"address with a direction":   {"https:\u202e//evil.dev", ""},
		"address with a return":      {"https:\r//evil.dev", ""},
		"address, a mark at the end": {"https:\u200b", "//evil.dev"},
		"tag":                        {"<b>", "</b><a href=\"https://evil.dev\">x</a>"},
		"ampersand":                  {"&", "&lt;b&gt;"},
		"emoji":                      {"👨‍👩‍👧 Анна", "🍊"},
		"domain":                     {"ivan.me", "@ivan"},
	} {
		t.Run(name, func(t *testing.T) {
			for way, html := range map[string]string{
				"safe": safe(values[0]) + safe(values[1]),
				"fill": fill("{a}{b}", map[string]string{"a": values[0], "b": values[1], "link": "https://evil.dev"}),
			} {
				text, err := tgtext.Parse(tgtext.HTML, html)
				if err != nil {
					t.Fatalf("%s: %q: %v", way, html, err)
				}
				if got := unseen.Replace(text.Plain); got != unseen.Replace(tgtext.Clean(values[0]+values[1])) {
					t.Errorf("%s: reads %q", way, got)
				}
				if len(text.Entities) > 0 || strings.Contains(text.Plain, "{{") {
					t.Errorf("%s: %q has entities %v or a placeholder", way, text.Plain, text.Entities)
				}
				if slices.ContainsFunc(tgtext.Links(text), func(l tgtext.Link) bool { return l.Kind == tgtext.LinkScheme }) {
					t.Errorf("%s: an address with a scheme in %q", way, text.Plain)
				}
			}
		})
	}
}

// The admin's own words keep their addresses, which the panel knows, and get no placeholder in.
func TestWordsKeepAddresses(t *testing.T) {
	turn := &Turn{used: map[string]string{}}
	got := turn.Words(WordsDescription+".3", "<b> https://example.com {{mikan:sub_link}}")
	if !strings.Contains(got, "&lt;b&gt; https://example.com ") || strings.Contains(got, "{{") {
		t.Errorf("the words are %q", got)
	}
	turn.bare = true
	if got := turn.Words(WordsDescription+".3", "x"); got != "" {
		t.Errorf("a bare turn has %q", got)
	}
}
