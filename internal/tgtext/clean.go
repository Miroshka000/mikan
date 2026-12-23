package tgtext

import "strings"

// Clean makes in s the changes Telegram makes in every text it is sent (TDLib,
// clean_input_string), so that what is checked is what a person gets: "acme\u202e.dev" is no
// address here and becomes one there. A control character other than a line feed turns into a
// space; a carriage return, U+2028 to U+202E (separators and direction marks) and three
// combining marks that draw lines go without a trace. A byte that is no UTF-8 becomes U+FFFD,
// as in any JSON. What Clean gave it leaves as it is.
func Clean(s string) string { return strings.Map(clean, s) }

// clean is what Telegram makes of a character, negative for nothing.
func clean(r rune) rune {
	switch {
	case r == '\n':
		return r
	case r == '\r', r >= 0x2028 && r <= 0x202E, r == 0x030A, r == 0x0333, r == 0x033F:
		return -1
	case r < ' ':
		return ' '
	}
	return r
}

// Unseen: a person does not see the character, and Links looks for an address as if it were not there:
// "https:\u200b//acme.dev" is one.
func Unseen(r rune) bool { return clean(r) < 0 || invisible(r) }

// cleaning is what Clean changes in s, a text in UTF-8.
func cleaning(s string) []Replacement {
	var at []Replacement
	for i, r := range s {
		if c := clean(r); c != r {
			with := ""
			if c >= 0 {
				with = string(c)
			}
			at = append(at, Replacement{Start: i, End: i + len(string(r)), With: with})
		}
	}
	return at
}
