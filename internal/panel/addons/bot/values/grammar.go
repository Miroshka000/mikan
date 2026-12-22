package values

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/panel/addons/bot/rules"
)

// What a placeholder begins and ends with. The beginning is the panel's own: a text with it and
// no placeholder behind it is refused, not sent.
const (
	opening = "{{mikan:"
	closing = "}}"
)

// The placeholders with a value (rules.Placeholders).
const (
	subLink  = "sub_link"
	happLink = "happ_link"
	appLink  = "import"
	subQR    = "sub_qr"
	miniApp  = "mini_app"
)

// phase is the phase of the platform this panel has: a placeholder of a later one is unknown.
const phase = 1

// Placeholder is one placeholder of rules.Placeholders.
type Placeholder struct {
	Name string
	// Arg is what must follow the name: the app of import.
	Arg string
	// User is the subscription named, 0 for the account's current one.
	User int64
	// Anchor is that of the page, "" for none.
	Anchor string
}

// String is the placeholder as an author writes it.
func (p Placeholder) String() string {
	out := opening + p.Name
	if p.Arg != "" {
		out += ":" + p.Arg
	}
	if p.User != 0 {
		out += ":" + strconv.FormatInt(p.User, 10)
	}
	if p.Anchor != "" {
		out += "#" + p.Anchor
	}
	return out + closing
}

// argument is what an argument may be: the id of an app, all that is ever written into an
// address from the addon's side but an anchor.
var argument = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// parse reads what stands between opening and closing.
func parse(body string) (Placeholder, bool) {
	rest, anchor, anchored := strings.Cut(body, "#")
	parts := strings.Split(rest, ":")
	p := Placeholder{Name: parts[0], Anchor: anchor}
	rule, ok := rules.Placeholders[p.Name]
	if !ok || rule.Phase > phase || anchored && (rule.Anchor == nil || !rule.Anchor.MatchString(anchor)) {
		return Placeholder{}, false
	}
	parts = parts[1:]
	if rule.Arg != "" {
		if len(parts) == 0 || !argument.MatchString(parts[0]) {
			return Placeholder{}, false
		}
		p.Arg, parts = parts[0], parts[1:]
	}
	if rule.User && len(parts) > 0 {
		if p.User, ok = userID(parts[0]); !ok {
			return Placeholder{}, false
		}
		parts = parts[1:]
	}
	return p, len(parts) == 0
}

// userID reads the id of a subscription written the one way a number is, so that a placeholder
// has one spelling (String).
func userID(s string) (int64, bool) {
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == s
}

// cut takes the placeholder off s, which begins with opening: what is between the marks, and
// where it ends. ok is false when it does not end.
func cut(s string) (body string, end int, ok bool) {
	n := strings.Index(s, closing)
	if n < 0 {
		return "", len(s), false
	}
	return s[len(opening):n], n + len(closing), true
}

// Whole reads a field that may be one placeholder and nothing else: an address of a button, a
// photo. allowed are the names it takes (rules.Param.Whole). ok is false for a value without any
// placeholder, which is the field's own to check.
func Whole(value string, allowed []string) (p Placeholder, ok bool, err error) {
	if !strings.Contains(value, opening) {
		return Placeholder{}, false, nil
	}
	if !strings.HasPrefix(value, opening) {
		return Placeholder{}, false, denied(value, whyWhole)
	}
	body, end, closed := cut(value)
	p, known := parse(body)
	switch {
	case !closed || !known:
		return Placeholder{}, false, denied(value, whyUnknown)
	case end != len(value):
		return Placeholder{}, false, denied(value, whyWhole)
	case !slices.Contains(allowed, p.Name):
		return Placeholder{}, false, denied(value, whyField)
	}
	return p, true, nil
}
