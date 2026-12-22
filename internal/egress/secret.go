package egress

import (
	"net/url"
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

// AddressWeak says whether a value of the query of a secret address, which is cut out on its own, is
// too easy to guess: the password of a gateway stands there. A number in the path is the account's
// more often than not, and the address goes out with it.
func AddressWeak(address string) bool {
	_, query, _ := strings.Cut(address, "?")
	query, _, _ = strings.Cut(query, "#")
	for pair := range strings.SplitSeq(query, "&") {
		name, value, named := strings.Cut(pair, "=")
		if !named {
			value = name // ?token
		}
		if read, err := url.QueryUnescape(value); err == nil {
			value = read
		}
		if utf8.RuneCountInString(value) >= RedactPartMin && SecretWeak(value) {
			return true
		}
	}
	return false
}

func madeOf(value, signs string) bool { return strings.Trim(value, signs) == "" }
