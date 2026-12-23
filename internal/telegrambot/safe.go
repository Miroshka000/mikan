package telegrambot

import (
	"html"
	"strings"

	"mikan/internal/bottext"
)

// A value of a message is text whatever it holds. Escaped, it is no markup; it may still read as a
// placeholder of the panel ("{{mikan:sub_link}}" would put the link in) or as an address with a
// scheme, for which the panel refuses the whole message. A mark that is as good as unseen breaks
// both. A bare domain and an @name the panel takes the link off itself.
const (
	// wordJoiner parts the braces: a placeholder is looked for in the text as it is.
	wordJoiner = "\u2060"
	// hairSpace parts a scheme from its slashes: an address is looked for with everything
	// invisible left out, a word joiner too (tgtext).
	hairSpace = "\u200a"
)

// noPlaceholder breaks "{{". A brace gets its mark whatever follows: the next value may begin with
// another one.
func noPlaceholder(s string) string { return strings.ReplaceAll(s, "{", "{"+wordJoiner) }

// plain is a value for a place that takes no markup, such as the text of a button.
func plain(s string) string {
	s = strings.ReplaceAll(noPlaceholder(s), ":/", ":"+hairSpace+"/")
	if strings.HasSuffix(s, ":") { // the slashes may come with what stands behind
		s += hairSpace
	}
	return s
}

// safe is a value for the HTML of a message.
func safe(s string) string { return html.EscapeString(plain(s)) }

// fill puts the values in place of the {variables} of a text of the admin's.
func fill(template string, vars map[string]string) string {
	broken := make(map[string]string, len(vars))
	for name, v := range vars {
		broken[name] = plain(v)
	}
	return bottext.Fill(template, broken)
}
