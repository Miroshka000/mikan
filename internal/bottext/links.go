package bottext

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/tgtext"
)

// LinksOf are the addresses the admin's setup shows subscribers, once each: of the menu's link
// buttons, of the channel, and those in the texts and the pages, linked or typed out. The
// buttons' and the channel's are as the admin wrote them; those in the texts are as a bot's
// message has them (tgtext). A button that is off shows nothing, and an address with a
// {variable} in it is none yet.
func LinksOf(c Config) []string {
	var out []string
	for _, text := range ShownTexts(c) {
		out = append(out, linksIn(text)...)
	}
	for _, b := range c.Buttons {
		if b.On && b.Action == "url" {
			out = append(out, b.URL)
		}
	}
	if link := c.Channel.Link(); link != "" {
		out = append(out, link)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ShownTexts are the texts of the admin's own a bot shows, as he wrote them: those of the
// messages and the pages of the menu that are on.
func ShownTexts(c Config) []string {
	t := c.Texts
	out := []string{t.Welcome, t.Main, t.Renew, t.Expiring, t.Expired, t.Traffic90, t.TrafficEnd, t.Reissued, t.Channel}
	for _, b := range c.Buttons {
		if b.On && b.Action == "page" {
			out = append(out, b.Text)
		}
	}
	return out
}

// typedLink is an address with its scheme in the middle of a text.
var typedLink = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s<>"«»]+`)

func linksIn(text string) []string {
	t, err := tgtext.Parse(tgtext.HTML, Template(text))
	if err != nil {
		return nil // no message can carry it either
	}
	var out []string
	for _, e := range t.Entities {
		if e.Type == tgtext.TextLink {
			out = append(out, e.URL)
		}
	}
	for _, link := range typedLink.FindAllString(t.Plain, -1) {
		if !strings.Contains(link, "{") {
			out = append(out, withoutTail(link))
		}
	}
	return out
}

// withoutTail drops the punctuation of the sentence an address stands in; a bracket closes one
// of the address's own when it has it.
func withoutTail(link string) string {
	for {
		cut := strings.TrimRight(link, ".,;:!?'")
		for _, pair := range []string{"()", "[]"} {
			if strings.HasSuffix(cut, pair[1:]) && strings.Count(cut, pair[:1]) < strings.Count(cut, pair[1:]) {
				cut = cut[:len(cut)-1]
			}
		}
		if cut == link {
			return link
		}
		link = cut
	}
}

const linkVar = "{link}"

// LinkPlaceholder puts the panel's placeholder of the subscription link of user in place of the
// {link} of a Template; the panel puts the link itself in as it sends the message. The panel
// takes a placeholder only between spaces, the ends of a line or the edges of a code that is
// nothing else, so that nothing is glued to the link. An admin writes "Link: {link}." all the
// same: such a one becomes code, which also makes it a tap to copy. Call it before Fill, or a
// value that reads {link} would become a link.
func LinkPlaceholder(template string, user int64) string {
	placeholder := "{{mikan:sub_link:" + strconv.FormatInt(user, 10) + "}}"
	var out strings.Builder
	done := 0
	for {
		i := strings.Index(template[done:], linkVar)
		if i < 0 {
			break
		}
		from, to := done+i, done+i+len(linkVar)
		out.WriteString(template[done:from])
		out.WriteString(bounded(placeholder, template[:from], template[to:]))
		done = to
	}
	out.WriteString(template[done:])
	return out.String()
}

var (
	tagRe     = regexp.MustCompile(`<[^>]*>`)
	codeOpens = regexp.MustCompile(`<(?:code|pre)[^>]*>$`)
	codeEnds  = regexp.MustCompile(`^</(?:code|pre)>`)
)

// bounded is the placeholder as it can stand between the HTML before and behind it.
func bounded(placeholder, before, behind string) string {
	if codeOpens.MatchString(before) && codeEnds.MatchString(behind) {
		return placeholder
	}
	left, right := tagRe.ReplaceAllString(before, ""), tagRe.ReplaceAllString(behind, "")
	openLeft := left == "" || strings.ContainsAny(left[len(left)-1:], " \t\n")
	openRight := right == "" || strings.ContainsAny(right[:1], " \t\n")
	if openLeft && openRight {
		return placeholder
	}
	if !within(before, "code") && !within(before, "pre") && !within(before, "a") {
		return "<code>" + placeholder + "</code>"
	}
	// Telegram has no code inside of a code or a link: spaces part it there.
	if !openLeft {
		placeholder = " " + placeholder
	}
	if !openRight {
		placeholder += " "
	}
	return placeholder
}

// within: the HTML so far leaves a tag of that name open.
func within(before, tag string) bool {
	opened := max(strings.LastIndex(before, "<"+tag+">"), strings.LastIndex(before, "<"+tag+" "))
	return opened > strings.LastIndex(before, "</"+tag+">")
}
