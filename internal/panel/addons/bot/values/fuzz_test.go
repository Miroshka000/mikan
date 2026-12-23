package values_test

import (
	"strings"
	"testing"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/tgtext"
)

// FuzzExpand holds whatever an addon writes to three rules: a value is in the text only for a
// placeholder of the one who gets it, no more often than it was asked for; nothing of another's
// is ever there; and the links of the text are those it had and the values.
func FuzzExpand(f *testing.F) {
	for _, s := range []string{
		"Ссылка: {{mikan:sub_link}}\n", "<code>{{mikan:sub_link:8}}</code>.", "vpn<code>{{mikan:sub_link}}</code>", "<code>{{mikan:sub_link}}</code>x", "<pre>{{mikan:happ_link}}</pre>.<code>{{mikan:sub_link:8}}</code>", "`{{mikan:happ_link}}` _x_",
		`\{\{mikan:sub\_link\}\}`, "[x](https://acme.dev/?{{mikan:sub_link}})", "https://acme.dev {{mikan:import:happ:7}} a.dev", "{{mikan:sub_link:1042}}",
		"<pre><code class=\"language-sh\">{{mikan:sub_link}}</code></pre>", "**>{{mikan:sub_link}}||", "&#123;{mikan:sub_link}}", "{{mikan:{{mikan:sub_link}}}}",
	} {
		for mode := range byte(4) {
			f.Add(s, mode)
		}
	}
	modes := []tgtext.Mode{tgtext.Plain, tgtext.HTML, tgtext.MarkdownV2, tgtext.Markdown}
	f.Fuzz(func(t *testing.T, src string, mode byte) {
		if strings.Contains(src, "ttt") { // a token the addon wrote itself
			return
		}
		m := modes[int(mode)%len(modes)]
		got, v, err := send(resolver(&panel{}), private, text, m, src)
		if err != nil {
			if strings.Contains(err.Error(), "ttt") {
				t.Fatalf("%q: a token in %v", src, err)
			}
			return
		}
		before, err := values.Parse(m, src)
		if err != nil {
			t.Fatal(err)
		}
		before = tgtext.Defuse(before, func(tgtext.Link) bool { return false })
		if strings.Contains(got.Plain, token("1042")) {
			t.Fatalf("%q: another's subscription in %q", src, got.Plain)
		}
		// Every value back in its place gives the text as it was.
		restored, links := got.Plain, map[string]int{}
		for _, l := range tgtext.Links(got) {
			links[l.URL]++
		}
		for _, l := range tgtext.Links(before) {
			links[l.URL]--
		}
		for _, k := range v.Known() {
			for rest := got.Plain; ; {
				_, behind, ok := strings.Cut(rest, k.Value)
				if !ok {
					break
				}
				if !echo.EndsValue(behind) && !strings.HasPrefix(behind, "?import=") { // the value of import begins with that of sub_link
					t.Fatalf("%q: glued to a value in %q", src, got.Plain)
				}
				rest = behind
			}
			restored = strings.ReplaceAll(restored, k.Value, "\x00")
		}
		if n := strings.Count(before.Plain, "{{mikan:"); strings.Count(restored, "\x00") != n || strings.Contains(restored, "ttt") {
			t.Fatalf("%q: %d placeholders give %q", src, n, got.Plain)
		}
		for url, n := range links {
			known := false
			for _, k := range v.Known() {
				known = known || strings.HasSuffix(url, k.Value) || strings.HasPrefix(k.Value, url)
			}
			if n != 0 && !known {
				t.Fatalf("%q: a link to %q, %d more than before", src, url, n)
			}
		}
	})
}
