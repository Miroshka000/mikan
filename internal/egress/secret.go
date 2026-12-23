package egress

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	digits    = "0123456789"
	hexDigits = digits + "abcdefABCDEF"
)

// SecretWeak says whether the value of a secret by reference is too easy to guess to go out to
// hosts: an addon that sends all values there are of its kind sees by the gap in the answer which
// one was cut out. The blanks around a value do not count: they get lost on the way.
func SecretWeak(value string) bool {
	value = strings.TrimSpace(value)
	least := SecretValueMinWithHosts
	switch {
	case madeOf(value, digits):
		least = SecretValueMinDigits
	case madeOf(value, hexDigits):
		least = SecretValueMinHex
	}
	return utf8.RuneCountInString(value) < least
}

// AddressWeak says whether a value of the query of a secret address is too easy to guess: the
// password of a gateway stands there. One long enough is cut out on its own; a shorter one is cut out
// with what stands around it, which hides a number only when that has a key in it. A number in the
// path is the account's more often than not, and the address goes out with it.
func AddressWeak(address string) bool {
	address, _, _ = strings.Cut(address, "#")
	path, query, _ := strings.Cut(address, "?")
	_, path, _ = strings.Cut(path, "://")
	_, path, _ = strings.Cut(path, "/")
	keyed, guessable := false, false
	for segment := range strings.SplitSeq(path, "/") {
		keyed = keyed || likeKey(unescaped(segment, url.PathUnescape))
	}
	for pair := range strings.SplitSeq(query, "&") {
		name, value, named := strings.Cut(pair, "=")
		if !named {
			value = name // ?token
		}
		value = unescaped(value, url.QueryUnescape)
		if utf8.RuneCountInString(value) >= RedactPartMin && SecretWeak(value) {
			return true
		}
		keyed = keyed || likeKey(value)
		guessable = guessable || strings.TrimSpace(value) != "" && madeOf(strings.TrimSpace(value), hexDigits)
	}
	return guessable && !keyed
}

func unescaped(text string, read func(string) (string, error)) string {
	if plain, err := read(text); err == nil {
		return plain
	}
	return text
}

// longKey are the characters of a part of an address no word and no name of a file has.
const longKey = 20

// likeKey tells a key from the words of an address, "webhooks" or "send.php": by its digits, which
// one of longKey characters may lack.
func likeKey(part string) bool {
	return !SecretWeak(part) && (strings.ContainsAny(part, digits) || utf8.RuneCountInString(part) >= longKey)
}

func madeOf(value, signs string) bool { return strings.Trim(value, signs) == "" }
