package bottext

import (
	"html"
	"regexp"
	"strings"
	"time"

	"mikan/internal/textutil"
)

// Render turns an admin's (or built-in) text into the bot's HTML: its Markdown becomes
// formatting (markdown.go), the rest is escaped, and the {variables} are filled in. A
// value is text whatever it holds: a subscriber's name with stars or tags stays as typed.
func Render(text string, vars map[string]string) string {
	return markdownHTML(text, func(s string) string { return textutil.Fill(s, vars, html.EscapeString) })
}

// Template is Render with the {variables} left for Fill: the HTML a bot without the admin's
// Markdown takes the texts in. Render never fills an address, so its braces go as &#123;, which
// Fill passes over.
func Template(text string) string {
	return hrefRe.ReplaceAllStringFunc(markdownHTML(text, html.EscapeString), func(href string) string {
		return strings.ReplaceAll(href, "{", "&#123;")
	})
}

// hrefRe is a link's tag as markdownHTML writes it: a text has its < and " escaped.
var hrefRe = regexp.MustCompile(`<a href="[^"]*">`)

// Fill puts the values, escaped, in place of the {variables} of a Template. A value may read as
// a placeholder of the panel (LinkPlaceholder), which would put a link in, or have the panel
// refuse the message: a word joiner, which nobody sees, breaks it.
func Fill(template string, vars map[string]string) string {
	escaped := make(map[string]string, len(vars))
	for name, v := range vars {
		escaped[name] = html.EscapeString(strings.ReplaceAll(v, "{mikan:", "{\u2060mikan:"))
	}
	return textutil.Fill(template, escaped, nil)
}

// Reissued is the text about a new link the admin issued. The old link no longer works and the
// message is there to hand the new one over: an admin's text that leaves it out gets it at the
// end.
func (c Config) Reissued() string {
	text := c.AllTexts().Reissued
	if !strings.Contains(text, "{link}") {
		text += "\n\n`{link}`"
	}
	return text
}

// The night, by the hours of the panel's zone (textutil.Zone), which NightZone names for others.
const (
	NightFrom = 22
	NightTo   = 9
	NightZone = "Europe/Moscow"
)

// Night: automatic notices then come without a sound. Most users live on Moscow time;
// a notice at 3 a.m. with a ring is how a bot gets reported as spam.
func Night(t time.Time) bool {
	h := t.In(textutil.Zone).Hour()
	return h >= NightFrom || h < NightTo
}
