package egress

import (
	"strings"
	"unicode/utf8"
)

// SecretWeak says whether the value of a secret by reference is too easy to guess to go out to
// hosts: an addon that sends all values there are of its kind sees by the gap in the answer which
// one was cut out. The blanks around a value do not count: they get lost on the way.
func SecretWeak(value string) bool {
	value = strings.TrimSpace(value)
	least := SecretValueMinWithHosts
	switch {
	case madeOf(value, "0123456789"):
		least = SecretValueMinDigits
	case madeOf(value, "0123456789abcdefABCDEF"):
		least = SecretValueMinHex
	}
	return utf8.RuneCountInString(value) < least
}

func madeOf(value, signs string) bool { return strings.Trim(value, signs) == "" }
