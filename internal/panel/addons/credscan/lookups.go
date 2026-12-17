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
	// minNodeKeyBody and maxNodeKeyBody bound the body of a join key worth decoding. Its JSON holds
	// the panel's pin and the PEM of a certificate and of a private key: never in under 256
	// characters of base64. The panel makes its nodes' keys on Ed25519 (nodetls.Generate), each
	// well within 8 KiB with the longest names a node has
	// (TestNodeKeysOfThePanelFitTheBodiesDecoded); a longer body holds a key of RSA, say, which no
	// node of the panel's has, and whose check alone takes milliseconds.
	minNodeKeyBody = 256
	maxNodeKeyBody = 8 << 10
	// maxNodeKeys bounds the bodies of join keys one value decodes: each is checked as a pair of a
	// certificate and its private key, and a value of keys alone would cost tens of times one of
	// words.
	maxNodeKeys = 32
)

// lookups are what of one value has been looked at: its distinct words and node keys' pins, as
// far as LoadSecrets reads them and Scan compares them (both count them here, in the same order,
// so that Scan stops where LoadSecrets stopped reading), and the bodies of the join keys decoded.
type lookups struct {
	keys     map[string]struct{} // words, and pins after a colon: MaxLookups of them
	nodeKeys map[string]struct{} // bodies of join keys: maxNodeKeys of them
}

func newLookups() lookups {
	return lookups{keys: map[string]struct{}{}, nodeKeys: map[string]struct{}{}}
}

// each calls f with every word and every node key's pin of str in turn, the one empty when the
// other is given, until f says what one is; past MaxLookups or maxNodeKeys of the value it is
// KindTooLarge.
func (l lookups) each(str string, f func(word, pin string) Kind) Kind {
	for word := range words(str) {
		if !l.take(word) {
			return KindTooLarge
		}
		if kind := f(word, ""); kind != "" {
			return kind
		}
	}
	for body := range nodeKeyBodies(str) {
		pin, kind := l.decode(body)
		if kind != "" {
			return kind
		}
		if pin == "" {
			continue
		}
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
	if _, ok := l.keys[key]; ok {
		return true
	}
	if len(l.keys) >= MaxLookups {
		return false
	}
	l.keys[key] = struct{}{}
	return true
}

// decode is the pin of the certificate in the join key of body, "" when body is no key or was
// decoded before (its pin was taken then); KindTooLarge for a body past maxNodeKeys.
func (l lookups) decode(body string) (pin string, kind Kind) {
	if _, ok := l.nodeKeys[body]; ok {
		return "", ""
	}
	if len(l.nodeKeys) >= maxNodeKeys {
		return "", KindTooLarge
	}
	l.nodeKeys[body] = struct{}{}
	return nodeKeyPin(body), ""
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

// nodeKeyBodies yields what follows each nodeKeyPrefix of str that may be a join key's body: its
// run of base64url, minNodeKeyBody to maxNodeKeyBody characters long.
func nodeKeyBodies(str string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for rest := str; ; {
			i := strings.Index(rest, nodeKeyPrefix)
			if i < 0 {
				return
			}
			rest = rest[i+len(nodeKeyPrefix):]
			body := keyRun(rest)
			if len(body) >= minNodeKeyBody && len(body) <= maxNodeKeyBody && !yield(body) {
				return
			}
			rest = rest[len(body):]
		}
	}
}

// keyRun is the run of base64url rest begins with. The letters of the prefix are base64url, so a
// run can hold the start of the next key: "mikan1.mikan1.<key>", or two keys with nothing
// between. The next prefix can only begin where the run's last letters are those of a prefix and
// its dot follows the run: there the run ends.
func keyRun(rest string) string {
	n := strings.IndexFunc(rest, notWord)
	if n < 0 {
		n = len(rest)
	}
	letters := strings.TrimSuffix(nodeKeyPrefix, ".")
	if strings.HasPrefix(rest[n:], ".") && strings.HasSuffix(rest[:n], letters) {
		return rest[:n-len(letters)]
	}
	return rest[:n]
}

// nodeKeyPin is the pin of the certificate in a join key, body being the key past its prefix.
// What does not decode to a whole key, its certificate and its private key, is no key: "", and
// nothing to compare.
func nodeKeyPin(body string) string {
	k, err := nodetls.DecodeKey(nodeKeyPrefix + body)
	if err != nil {
		return ""
	}
	pin, err := nodetls.Fingerprint(k.CertPEM)
	if err != nil {
		return ""
	}
	return pin
}
