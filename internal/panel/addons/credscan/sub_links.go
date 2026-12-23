package credscan

import (
	"iter"
	"strings"
)

// schemeChars are those of the scheme an address begins with, addressChars those it goes on with
// past the path's first segment: of the ones an address may have, none a text puts around it.
var (
	schemeChars  = charsOf("0-9A-Za-z+.-")
	addressChars = charsOf("0-9A-Za-z_.~:/?#@!$&+=%-")
	segmentChars = charsOf("0-9A-Za-z_~%-")
)

// subLinks yields the addresses in text whose path begins with the subscriptions' path, whole.
// The host may be any: the panel's domain, its address, the subscriptions' own domain and a
// former one all serve the same links. In the bytes of a format (binary) nothing tells where an
// address ends, so there it is only up to the end of that path: the token after it is found by
// its value.
func subLinks(text, subPath string, binary bool) iter.Seq[span] {
	return func(yield func(span) bool) {
		if subPath == "" {
			return
		}
		past := 0 // the end of the address before: another inside it goes with it
		for segment := range occurrences(text, "/"+subPath) {
			if segment.from < past || !binary && !segmentEnds(text[segment.to:]) {
				continue
			}
			from, ok := addressStart(text[:segment.from])
			if !ok {
				continue
			}
			past = segment.to
			if !binary {
				past += len(strings.TrimRight(text[segment.to:segment.to+addressChars.lead(text[segment.to:], len(text))], ".:!?"))
			}
			if !yield(span{from, past}) {
				return
			}
		}
	}
}

// segmentEnds: a segment of a path ends where rest begins. A dot is a part of it only before
// more of it: the last one of a sentence is not.
func segmentEnds(rest string) bool {
	rest = strings.TrimPrefix(rest, ".")
	return rest == "" || !segmentChars[rest[0]]
}

// addressStart is where the address begins before ends with the scheme and the host of, so that
// the path that follows begins there; ok is false when before ends with none. Back from its end,
// the first character no host has must be the last of "://". The search stops there, at the
// latest at the slash of the segment before: over all the segments of a string it reads each
// character once.
func addressStart(before string) (from int, ok bool) {
	i := strings.LastIndexAny(before, "/ \t\r\n\"'<>")
	if i < 2 || i == len(before)-1 || before[i-2:i+1] != "://" {
		return 0, false
	}
	for from = i - 2; from > 0 && schemeChars[before[from-1]]; {
		from--
	}
	return from, true
}
