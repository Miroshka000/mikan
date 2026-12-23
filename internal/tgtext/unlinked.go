package tgtext

import "strings"

// Unlinked is a text of somebody else's, as the name of a subscription or the words of an addon, on
// one line, of which no messenger makes a link: a space parts a scheme from its address, and the rest
// is defused (Defuse).
func Unlinked(s string) Text {
	t := Text{Plain: Clean(strings.Join(strings.Fields(s), " "))}
	for {
		var at []Replacement
		for _, l := range Links(t) {
			if l.Kind == LinkScheme {
				colon := l.Start + strings.IndexByte(l.URL, ':') + 1
				at = append(at, Replacement{Start: colon, End: colon, With: " "})
			}
		}
		if len(at) == 0 {
			return Defuse(t, func(Link) bool { return false })
		}
		t = t.Splice(at) // an address in the path of another shows only now
	}
}
