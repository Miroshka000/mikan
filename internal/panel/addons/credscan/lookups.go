package credscan

import (
	"iter"
	"strings"

	"mikan/internal/nodetls"
)

const (
	// minWord and maxWord bound the words looked up: a subscription's token is 24 characters, an
	// imported one (Remnawave's short UUID, 3x-ui's subId) 16 and up to 128, a webhook's secret
	// 46 and an API key 43.
	minWord = 16
	maxWord = 128
	// maxBlob is the longest run of base64's characters taken apart into words. A longer one is a
	// blob, an image say: a token is pasted into a field or a sentence, not into one, and its
	// pieces would ask the database about thousands of words.
	maxBlob = 1 << 10
	// nodeKeyPrefix starts a node's join key (nodetls.Key.Encode).
	nodeKeyPrefix = "mikan1."
)

// lookups are the distinct words and node keys of one value, as far as LoadSecrets reads them
// and Scan compares them: both count them here, in the same order, so that Scan stops where
// LoadSecrets stopped reading.
type lookups map[string]struct{}

// each calls f with every word and every node key's pin of str in turn, the one empty when the
// other is given, until f says what one is; past MaxLookups of the value it is KindTooLarge.
func (l lookups) each(str string, f func(word, pin string) Kind) Kind {
	for word := range words(str) {
		if !l.take(word) {
			return KindTooLarge
		}
		if kind := f(word, ""); kind != "" {
			return kind
		}
	}
	for pin := range nodeKeyPins(str) {
		// A colon, which no word has, keeps a pin apart from a word of the same letters.
		if !l.take(":" + pin) {
			return KindTooLarge
		}
		if kind := f("", pin); kind != "" {
			return kind
		}
	}
	return ""
}

// take counts key once; false when it is one past MaxLookups.
func (l lookups) take(key string) bool {
	if _, ok := l[key]; ok {
		return true
	}
	if len(l) >= MaxLookups {
		return false
	}
	l[key] = struct{}{}
	return true
}

// words yields the words of str a secret of the tables could be: whole runs of [A-Za-z0-9_-] of
// minWord to maxWord characters, outside the blobs (maxBlob).
func words(str string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for chunk := range strings.FieldsFuncSeq(str, notBase64) {
			if len(chunk) > maxBlob {
				continue
			}
			for word := range strings.FieldsFuncSeq(chunk, notWord) {
				if len(word) >= minWord && len(word) <= maxWord && !yield(word) {
					return
				}
			}
		}
	}
}

// notWord: r is no character of the tokens the tables keep, [A-Za-z0-9_-].
func notWord(r rune) bool {
	return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '_' || r == '-')
}

// notBase64: r is no character of base64 in either alphabet, nor its padding.
func notBase64(r rune) bool {
	return notWord(r) && r != '+' && r != '/' && r != '='
}

// nodeKeyPins yields the pin of the certificate in each node's join key of str: nodeKeyPrefix
// and the base64url of a whole key.
func nodeKeyPins(str string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for rest := str; ; {
			i := strings.Index(rest, nodeKeyPrefix)
			if i < 0 {
				return
			}
			rest = rest[i+len(nodeKeyPrefix):]
			n := strings.IndexFunc(rest, notWord)
			if n < 0 {
				n = len(rest)
			}
			if pin, ok := nodeKeyPin(rest[:n]); ok && !yield(pin) {
				return
			}
			rest = rest[n:]
		}
	}
}

// nodeKeyPin is the pin of the certificate in a join key, body being the key past its prefix.
// What does not decode to a whole key, its certificate and its private key, is no key: false,
// and nothing to compare.
func nodeKeyPin(body string) (string, bool) {
	k, err := nodetls.DecodeKey(nodeKeyPrefix + body)
	if err != nil {
		return "", false
	}
	pin, err := nodetls.Fingerprint(k.CertPEM)
	return pin, err == nil
}
