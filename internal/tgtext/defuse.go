package tgtext

import "strings"

// Defuse takes the links off the text that Telegram would make of it itself, but for those keep
// allows: an address without a scheme, an e-mail, an @name. A word joiner behind every dot and
// "@" of it leaves nothing Telegram knows, and a person reads the same. A subscription named
// "ivan.example" is then no reason to refuse a message.
//
// With a scheme before it an address stays a link whatever is in it, and a link of the author's
// is one by its entity. Defuse leaves both as they are: a message with one that is not allowed
// is to be refused (LinkScheme, LinkText, LinkAccount).
//
// A text may get longer than Telegram takes; that is for the sender to check.
func Defuse(t Text, keep func(Link) bool) Text {
	var defused, left []Link
	for _, l := range addresses(t) {
		if l.automatic() && !keep(l) {
			defused = append(defused, l)
		} else {
			left = append(left, l)
		}
	}
	// Where the text has a joiner in such a place already it gets one more, so that Undefuse
	// gives back the text as it was.
	var at []Replacement
	for i := range len(t.Plain) {
		if !defusable(rune(t.Plain[i])) {
			continue
		}
		joined := strings.HasPrefix(t.Plain[i+1:], string(wordJoiner))
		if covers(&defused, i) || joined && !covers(&left, i) {
			at = append(at, Replacement{Start: i + 1, End: i + 1, With: string(wordJoiner)})
		}
	}
	return t.Splice(at)
}

// covers: offset is in one of the links, which are in order and apart. It drops those before
// offset, for the offsets asked about only grow.
func covers(links *[]Link, offset int) bool {
	for len(*links) > 0 && (*links)[0].End <= offset {
		*links = (*links)[1:]
	}
	return len(*links) > 0 && (*links)[0].Start <= offset
}

// defusable: Telegram makes no link of a text with a word joiner behind this character.
func defusable(r rune) bool { return r == '.' || r == '@' }

var undefuser = strings.NewReplacer("."+string(wordJoiner), ".", "@"+string(wordJoiner), "@")

// Undefuse gives back a text Defuse gave, or a piece of it, as it was before. It is only for
// those: from any other it takes a word joiner its author put behind a dot. An address Defuse
// left as it was may lose one too, if it had any.
func Undefuse(s string) string { return undefuser.Replace(s) }
