package tgtext

import (
	"math"
	"slices"
	"strings"
)

// Defuse takes the links off the text that Telegram would make of it itself, but for those keep
// allows: an address without a scheme, an e-mail, an @name. A word joiner behind every dot and
// "@" of it leaves nothing Telegram knows, and a person reads the same. A subscription named
// "ivan.example" is then no reason to refuse a message.
//
// With a scheme before it an address stays a link whatever is in it, and a link of the author's
// is one by its entity. Defuse leaves both as they are: a message with one that is not allowed
// is to be refused (LinkScheme, LinkInside, LinkText, LinkAccount). An address keep allows goes
// all the same when it has an @name or another link in it that keep does not.
//
// A text may get longer than Telegram takes; that is for the sender to check.
func Defuse(t Text, keep func(Link) bool) Text {
	defused, left := parted(addresses(t), keep)
	// Where the text has a joiner in such a place already it gets one more, so that Undefuse
	// gives back the text as it was.
	var at []Replacement
	for i := range len(t.Plain) {
		if !defusable(rune(t.Plain[i])) {
			continue
		}
		marked := strings.HasPrefix(t.Plain[i+1:], string(wordJoiner))
		if covers(&defused, i) || marked && !covers(&left, i) {
			at = append(at, Replacement{Start: i + 1, End: i + 1, With: string(wordJoiner)})
		}
	}
	return t.Splice(at)
}

// parted are the pieces of the text the links to defuse take, and those of the links left.
func parted(links []Link, keep func(Link) bool) (defused, left []Range) {
	off := make([]bool, len(links))
	next := math.MaxInt // where the nearest link to defuse behind this one starts
	for i, l := range slices.Backward(links) {
		off[i] = l.automatic() && (next < l.End || !keep(l))
		if off[i] {
			next = l.Start
		}
	}
	for i, l := range links {
		if off[i] {
			defused = extended(defused, l)
		} else {
			left = extended(left, l)
		}
	}
	return defused, left
}

// extended adds a link to pieces that are in order and apart. It starts not before the last of them.
func extended(pieces []Range, l Link) []Range {
	if n := len(pieces); n > 0 && l.Start < pieces[n-1].End {
		pieces[n-1].End = max(pieces[n-1].End, l.End)
		return pieces
	}
	return append(pieces, Range{Start: l.Start, End: l.End})
}

// covers: offset is in one of the pieces, which are in order and apart. It drops those before
// offset, for the offsets asked about only grow.
func covers(pieces *[]Range, offset int) bool {
	for len(*pieces) > 0 && (*pieces)[0].End <= offset {
		*pieces = (*pieces)[1:]
	}
	return len(*pieces) > 0 && (*pieces)[0].Start <= offset
}

// defusable: Telegram makes no link of a text with a word joiner behind this character.
func defusable(r rune) bool { return r == '.' || r == '@' }

var undefuser = strings.NewReplacer("."+string(wordJoiner), ".", "@"+string(wordJoiner), "@")

// Undefuse gives back a text Defuse gave, or a piece of it, as it was before. It is only for
// those: from any other it takes a word joiner its author put behind a dot. An address Defuse
// left as it was may lose one too, if it had any.
func Undefuse(s string) string { return undefuser.Replace(s) }
