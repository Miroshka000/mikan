package bottext

import (
	"html"
	"strings"
	"testing"
	"unicode/utf8"

	"mikan/internal/textutil"
	"mikan/internal/tgapi"
)

// The admin's Markdown becomes the bot's HTML; what is not Markdown stays as typed.
func TestMarkdownHTML(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// Plain texts of before read the same.
		{"Hello, world", "Hello, world"},
		{"a < b & c > d", "a &lt; b &amp; c &gt; d"},
		{`<b>not a tag</b> "q" 'a'`, "&lt;b&gt;not a tag&lt;/b&gt; &#34;q&#34; &#39;a&#39;"},
		{"snake_case_name and my_bot", "snake_case_name and my_bot"},
		{"2 * 3 * 4 = 24", "2 * 3 * 4 = 24"},
		{"a ** b", "a ** b"},
		{"* item\n* item", "* item\n* item"},
		{"- one\n- two\n1. three", "- one\n- two\n1. three"},
		{"50% off_ now", "50% off_ now"},
		{"a || b", "a || b"},
		{"~ tilde ~", "~ tilde ~"},
		{"#hashtag", "#hashtag"},
		{"line one\n\nline two", "line one\n\nline two"},
		{"price: 100₽ (month)", "price: 100₽ (month)"},
		{"[not a link]", "[not a link]"},
		{"[x] (y)", "[x] (y)"},
		// The marks.
		{"**bold**", "<b>bold</b>"},
		{"*italic* and _italic_", "<i>italic</i> and <i>italic</i>"},
		{"__under__", "<u>under</u>"},
		{"~~gone~~", "<s>gone</s>"},
		{"||secret||", "<tg-spoiler>secret</tg-spoiler>"},
		{"`a < b`", "<code>a &lt; b</code>"},
		{"`` a ` b ``", "<code>a ` b</code>"},
		{"```\nx := <1>\n```", "<pre>x := &lt;1&gt;</pre>"},
		{"```go\nfmt.Println()\n```", `<pre><code class="language-go">fmt.Println()</code></pre>`},
		{"> quoted\n> more\nafter", "<blockquote>quoted\nmore</blockquote>\nafter"},
		{"# Title", "<b>Title</b>"},
		{"## Title ##", "<b>Title</b>"},
		{"# C#", "<b>C#</b>"},
		{"# **bold** title", "<b>bold title</b>"},
		{"[site](https://example.com)", `<a href="https://example.com">site</a>`},
		{"[bot](tg://resolve?domain=x)", `<a href="tg://resolve?domain=x">bot</a>`},
		{"[old](http://example.com)", `<a href="http://example.com">old</a>`},
		{`[t](https://e.com/?a=1&b="2")`, `<a href="https://e.com/?a=1&amp;b=&#34;2&#34;">t</a>`},
		{`[t](https://e.com/x "Title")`, `<a href="https://e.com/x">t</a>`},
		{"[**b** _i_](https://e.com)", `<a href="https://e.com"><b>b</b> <i>i</i></a>`},
		// Nesting.
		{"**bold _italic_ bold**", "<b>bold <i>italic</i> bold</b>"},
		{"*a **b** c*", "<i>a <b>b</b> c</i>"},
		{"**a `**` b**", "<b>a <code>**</code> b</b>"},
		{"**a\nb**", "<b>a\nb</b>"},
		{"> **x** [y](https://e.com)", `<blockquote><b>x</b> <a href="https://e.com">y</a></blockquote>`},
		// Premium emoji, Telegram's own Markdown: the plain emoji stays inside for whoever
		// cannot see it; inside marks and links too, never inside code.
		{"![👍](tg://emoji?id=5368324170671202286) Hi", `<tg-emoji emoji-id="5368324170671202286">👍</tg-emoji> Hi`},
		{"**![🔥](tg://emoji?id=1)hot**", `<b><tg-emoji emoji-id="1">🔥</tg-emoji>hot</b>`},
		{"[![🇷🇺](tg://emoji?id=2) site](https://e.com)", `<a href="https://e.com"><tg-emoji emoji-id="2">🇷🇺</tg-emoji> site</a>`},
		{"![1️⃣](tg://emoji?id=3)", `<tg-emoji emoji-id="3">1️⃣</tg-emoji>`},
		{"`![👍](tg://emoji?id=4)`", "<code>![👍](tg://emoji?id=4)</code>"},
		// Escapes.
		{`\*not italic\*`, "*not italic*"},
		{`\_x\_ \\`, `_x_ \`},
		{`a\b`, `a\b`},
	} {
		if got := markdownHTML(c.in, func(s string) string { return textutil.Fill(s, nil, html.EscapeString) }); got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// What is broken or not allowed stays text: never a tag without its pair, never a link
// Telegram or the subscriber should not follow.
func TestMarkdownBroken(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"**open", "**open"},
		{"close**", "close**"},
		{"*a **b*", "<i>a **b</i>"},
		{"``` never closed", "``` never closed"},
		{"```\nnever closed", "<pre>never closed</pre>"},
		{"```\n```", "```\n```"},
		{"`open", "`open"},
		{"[x](javascript:alert(1))", "[x](javascript:alert(1))"},
		{"[x](data:text/html,<b>)", "[x](data:text/html,&lt;b&gt;)"},
		{"[x](//e.com)", "[x](//e.com)"},
		{"[x](https://)", "[x](https://)"},
		{"[x](https://user:pw@e.com)", "[x](https://user:pw@e.com)"},
		{"[](https://e.com)", "[](https://e.com)"},
		{"[x](https://e.com) more", `<a href="https://e.com">x</a> more`},
		{"[a\nb](https://e.com)", "[a\nb](https://e.com)"},
		{"[x](https://e.com\" onclick=\"y)", "[x](https://e.com&#34; onclick=&#34;y)"},
		{">", "&gt;"},
		{"# ", "# "},
		{"***", "***"},
		{"****", "****"},
		{"<script>alert(1)</script>", "&lt;script&gt;alert(1)&lt;/script&gt;"},
		{"**<i>x</i>**", "<b>&lt;i&gt;x&lt;/i&gt;</b>"},
		// A premium emoji Telegram would refuse stays as typed: no emoji, no id, a word.
		{"![ok](tg://emoji?id=1)", "![ok](tg://emoji?id=1)"},
		{"![1](tg://emoji?id=1)", "![1](tg://emoji?id=1)"},
		{"![👍 👍](tg://emoji?id=1)", "![👍 👍](tg://emoji?id=1)"},
		{"![👍](tg://emoji?id=)", "![👍](tg://emoji?id=)"},
		{"![👍](tg://emoji?id=12345678901234567890)", "![👍](tg://emoji?id=12345678901234567890)"},
		{"![👍](tg://emoji?id=1x)", "![👍](tg://emoji?id=1x)"},
		{"![<b>](tg://emoji?id=1)", "![&lt;b&gt;](tg://emoji?id=1)"},
		{"![👍](https://e.com)", "!<a href=\"https://e.com\">👍</a>"},
		{"!", "!"},
		{"wow![", "wow!["},
	} {
		if got := markdownHTML(c.in, func(s string) string { return textutil.Fill(s, nil, html.EscapeString) }); got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// Every tag the converter opens it closes, in order, whatever the input: Telegram refuses
// a message with a tag out of place.
func TestMarkdownBalanced(t *testing.T) {
	marks := []string{"*", "**", "_", "__", "~~", "||", "`", "```", "[", "](https://e.com)", "> ", "# ", "\n", "\\", "a", " ", "<", "&", "![👍](tg://emoji?id=1)", "!["}
	seed := uint32(1)
	next := func() int {
		seed = seed*1664525 + 1013904223
		return int(seed >> 16)
	}
	for n := 0; n < 5000; n++ {
		var b strings.Builder
		for k := next()%12 + 1; k > 0; k-- {
			b.WriteString(marks[next()%len(marks)])
		}
		in := b.String()
		out := markdownHTML(in, func(s string) string { return textutil.Fill(s, nil, html.EscapeString) })
		if err := balanced(out); err != "" {
			t.Fatalf("%q -> %q: %s", in, out, err)
		}
		if utf8.RuneCountInString(tgapi.PlainText(out)) > utf8.RuneCountInString(in) {
			t.Fatalf("%q -> %q: the text grew", in, out)
		}
	}
}

// balanced checks the tags of out nest; "" when they do.
func balanced(out string) string {
	var stack []string
	for {
		i := strings.IndexByte(out, '<')
		if i < 0 {
			break
		}
		j := strings.IndexByte(out[i:], '>')
		if j < 0 {
			return "a tag without its end"
		}
		tag := out[i+1 : i+j]
		out = out[i+j+1:]
		if name, ok := strings.CutPrefix(tag, "/"); ok {
			if len(stack) == 0 || stack[len(stack)-1] != name {
				return "</" + name + "> out of place"
			}
			stack = stack[:len(stack)-1]
			continue
		}
		name, _, _ := strings.Cut(tag, " ")
		for _, open := range stack {
			if open == name {
				return "<" + name + "> inside itself"
			}
		}
		stack = append(stack, name)
	}
	if len(stack) > 0 {
		return "unclosed " + strings.Join(stack, ",")
	}
	return ""
}

// The variables are filled after the Markdown: a subscriber's name with marks or tags in
// it stays text, and a variable inside a mark is formatted with it.
func TestRenderVariables(t *testing.T) {
	vars := map[string]string{"name": "**<b>Ivan</b>** _x_ [a](https://e.com)", "brand": "Mikan & Co"}
	got := Render("**{name}** of {brand}: `{brand}` [{brand}](https://e.com/{brand})", vars)
	want := `<b>**&lt;b&gt;Ivan&lt;/b&gt;** _x_ [a](https://e.com)</b> of Mikan &amp; Co: <code>Mikan &amp; Co</code> <a href="https://e.com/{brand}">Mikan &amp; Co</a>`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}

// A long text stays the length it was: the marks go, nothing is added to what Telegram
// counts (it counts the text, not the tags), so the 3000 letters of a text stay under 4096.
func TestMarkdownLength(t *testing.T) {
	in := strings.Repeat("**ab** _cd_ `ef` [gh](https://e.com) ", 100)
	out := Render(in, nil)
	if n, m := utf8.RuneCountInString(tgapi.PlainText(out)), utf8.RuneCountInString(in); n >= m {
		t.Fatalf("the text grew: %d letters from %d", n, m)
	}
	long := strings.Repeat("я", maxText)
	if got := tgapi.PlainText(Render(long, nil)); got != long {
		t.Fatal("a long plain text changed")
	}
}
