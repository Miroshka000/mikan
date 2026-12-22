package tgtext

import "unicode/utf8"

// Clean makes in s the changes Telegram makes in every text it is sent (TDLib,
// clean_input_string), so that what is checked is what a person gets: "acme\u202e.dev" is no
// address here and becomes one there. A control character other than a line feed turns into a
// space; a carriage return, U+2028 to U+202E (separators and direction marks) and three
// combining marks that draw lines go without a trace. A byte that is no UTF-8 becomes U+FFFD,
// as in any JSON. What Clean gave it leaves as it is.
func Clean(s string) string {
	at := cleaning(s)
	if len(at) == 0 {
		return s
	}
	return NewEdit(s, at).Text()
}

// cleaning is what Clean replaces in s.
func cleaning(s string) []Replacement {
	var at []Replacement
	for i, r := range s {
		with := ""
		size := utf8.RuneLen(r)
		switch {
		case r == '\n':
			continue
		case r == '\r', r >= 0x2028 && r <= 0x202E, r == 0x030A, r == 0x0333, r == 0x033F:
		case r < ' ':
			with = " "
		case r == utf8.RuneError:
			if _, size = utf8.DecodeRuneInString(s[i:]); size > 1 {
				continue
			}
			with = string(utf8.RuneError)
		default:
			continue
		}
		at = append(at, Replacement{Start: i, End: i + size, With: with})
	}
	return at
}
