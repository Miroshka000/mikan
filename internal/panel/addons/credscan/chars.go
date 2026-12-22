package credscan

import (
	"iter"
	"unicode/utf8"
)

// chars is a set of characters of ASCII.
type chars [256]bool

// charsOf is the set of the characters in list, "a-z" standing for a range of them. A dash that
// stands for itself comes last.
func charsOf(list string) *chars {
	var set chars
	for i := 0; i < len(list); i++ {
		first, last := list[i], list[i]
		if i+2 < len(list) && list[i+1] == '-' {
			last = list[i+2]
			i += 2
		}
		for c := int(first); c <= int(last); c++ {
			set[c] = true
		}
	}
	return &set
}

var (
	digits    = charsOf("0-9")
	hexDigits = charsOf("0-9a-fA-F")
	base62    = charsOf("0-9A-Za-z")
	// base64url are the characters of the tokens the tables keep, too: those of a word.
	base64url = charsOf("0-9A-Za-z_-")
	// base64Any are those of base64 in either alphabet, base64Padded with its padding.
	base64Any    = charsOf("0-9A-Za-z+/_-")
	base64Padded = charsOf("0-9A-Za-z+/_=-")
	padding      = charsOf("=")
)

// lead is how many characters of the set text begins with, most at the most.
func (set *chars) lead(text string, most int) int {
	n := 0
	for n < len(text) && n < most && set[text[n]] {
		n++
	}
	return n
}

// runs yields the whole runs of the set's characters in text, least or longer.
func (set *chars) runs(text string, least int) iter.Seq[span] {
	return func(yield func(span) bool) {
		for i := 0; i < len(text); i++ {
			n := set.lead(text[i:], len(text))
			if n >= least && !yield(span{i, i + n}) {
				return
			}
			i += n
		}
	}
}

// hasText: somewhere in b is text as long as the shortest credential, in UTF-16 too. Of random
// bytes not one stretch in a million is.
func hasText(b []byte) bool {
	for i, n := 0, 0; i < len(b); {
		char, size := utf8.DecodeRune(b[i:])
		if char == utf8.RuneError || char < ' ' && char != 0 {
			n = 0
		} else if n += size; n >= shortest {
			return true
		}
		i += size
	}
	return false
}

// isBinary: text is no text but the bytes of some format, a pickle or a row of a database: no
// UTF-8, or with control characters in it. A string in it begins and ends where the format's
// lengths say, and the byte beside it may be a letter.
func isBinary(text string) bool {
	for i := range len(text) {
		if c := text[i]; c < ' ' && c != '\t' && c != '\n' && c != '\r' {
			return true
		}
	}
	return !utf8.ValidString(text)
}
