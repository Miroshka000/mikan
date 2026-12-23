package bottext

import (
	"slices"
	"strings"
	"testing"

	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
)

func TestLinksOf(t *testing.T) {
	c := Default("ru")
	c.Buttons = append(c.Buttons,
		MenuButton{Action: "url", On: true, URL: "tg://resolve?domain=mikan"},
		MenuButton{Action: "url", URL: "https://off.example"},
		MenuButton{Action: "page", On: true, Text: "(https://page.example/a_(b)). «vless://id@page.example:443#x»"},
		MenuButton{Action: "page", Text: "https://off.example/page"})
	c.Texts.Main = "[Правила](https://Acme.example) и `https://acme.example/code`, https://acme.example/{name}\nhttps://acme.example/code!"
	c.Texts.Channel = "[{brand}](https://acme.example/?a=1&b=2)"
	c.Channel = tgapi.Channel{Chat: "@mikan_news"}
	want := []string{"https://acme.example/", "https://acme.example/?a=1&b=2", "https://acme.example/code", "https://page.example/a_(b)", "https://t.me/mikan_news",
		"tg://resolve?domain=mikan", "vless://id@page.example:443#x"}
	if got := LinksOf(c); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	if got := LinksOf(Default("en")); len(got) != 0 {
		t.Errorf("a bot nobody set up: %q", got)
	}
}

// The panel takes every placeholder made of an admin's {link}, whatever stands around it, and
// the text reads the same but for a space inside a code or a link.
func TestLinkPlaceholder(t *testing.T) {
	const ph = "{{mikan:sub_link:7}}"
	for text, want := range map[string]string{
		"{link}":                         ph,
		"Ссылка: {link}\nдальше":         "Ссылка: " + ph + "\nдальше",
		"Ссылка: {link}.":                "Ссылка: <code>" + ph + "</code>.",
		"({link})":                       "(<code>" + ph + "</code>)",
		"**Ссылка:**{link}":              "<b>Ссылка:</b><code>" + ph + "</code>",
		"{link}{link}":                   "<code>" + ph + "</code><code>" + ph + "</code>",
		"«`{link}`»":                     "«<code>" + ph + "</code>»",
		"`sub={link}`":                   "<code>sub= " + ph + "</code>",
		"```sh\n{link}\n```":             `<pre><code class="language-sh">` + ph + "</code></pre>",
		"```\ncurl '{link}'\n```":        "<pre>curl &#39; " + ph + " &#39;</pre>",
		"[({link})](https://e.example)":  `<a href="https://e.example">( ` + ph + " )</a>",
		"[x](https://e.example/{link}) ": `<a href="https://e.example/&#123;link}">x</a> `,
	} {
		got := LinkPlaceholder(Template(text), 7)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		allowed(t, got, ph)
	}
	// A value never becomes a link: the placeholder is there before the values.
	if got := Fill(LinkPlaceholder(Template("{name} {link}"), 7), map[string]string{"name": "{link}"}); got != "{link} "+ph {
		t.Errorf("a name of {link}: %q", got)
	}
	if got := Fill("{{name}!", map[string]string{"name": "{{mikan:sub_link:8}}"}); strings.Contains(got, "{{mikan:") {
		t.Errorf("a name of a placeholder: %q", got)
	}
}

// allowed checks each placeholder of a message by the panel's rule for its borders.
func allowed(t *testing.T, html, placeholder string) {
	t.Helper()
	text, err := tgtext.Parse(tgtext.HTML, html)
	if err != nil {
		t.Fatalf("%q: %v", html, err)
	}
	space := func(s string) bool { return s == "" || strings.Trim(s, " \n") == "" }
	for at := 0; ; {
		i := strings.Index(text.Plain[at:], placeholder)
		if i < 0 {
			return
		}
		from, to := at+i, at+i+len(placeholder)
		at = to
		whole := false
		for n, r := range text.Ranges() {
			kind := text.Entities[n].Type
			whole = whole || (kind == tgtext.Code || kind == tgtext.Pre) && r == tgtext.Range{Start: from, End: to}
		}
		if !whole && (!space(text.Plain[max(0, from-1):from]) || !space(text.Plain[to:min(to+1, len(text.Plain))])) {
			t.Errorf("%q: the panel would not take the placeholder at %d", html, from)
		}
	}
}
