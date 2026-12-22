package credscan

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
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
	// subTokenLen is the length of the tokens the panel makes for its subscriptions
	// (domain.Users), letters and digits.
	subTokenLen = 24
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

// nodeKeyChars are those of a join key's body, and the breaks between its lines: who reads the
// key skips them (nodetls.DecodeKey), so one broken into lines is a key all the same.
var nodeKeyChars = charsOf("0-9A-Za-z_\r\n-")

// lookups are what of one value has been looked at: its distinct words and node keys' pins, as
// far as LoadSecrets reads them and Scan compares them (both count them here, in the same order,
// so that Scan stops where LoadSecrets stopped reading), and the bodies of the join keys decoded.
type lookups struct {
	keys     map[string]struct{} // words, and pins after a colon: MaxLookups of them
	nodeKeys map[string]string   // bodies of join keys, maxNodeKeys of them, and their pins
}

func newLookups() lookups {
	return lookups{keys: map[string]struct{}{}, nodeKeys: map[string]string{}}
}

// hits yields where text holds a word or a node key f knows, asking f about every word and every
// node key's pin in turn, the one empty when the other is given. Past MaxLookups or maxNodeKeys
// of the value it is KindTooLarge.
func (l lookups) hits(text string, binary bool, f func(word, pin string) Kind) iter.Seq[hit] {
	return func(yield func(hit) bool) {
		for at := range words(text, binary) {
			kind, word := KindTooLarge, text[at.from:at.to]
			if l.take(word) {
				kind = f(word, "")
			}
			if kind != "" && !yield(hit{kind, at}) {
				return
			}
		}
		for prefix := range occurrences(text, nodeKeyPrefix) {
			body := nodeKeyBody(text[prefix.to:])
			if body == "" {
				continue
			}
			if kind := l.nodeKeyKind(body, f); kind != "" && !yield(hit{kind, span{prefix.from, prefix.to + len(body)}}) {
				return
			}
		}
	}
}

// nodeKeyKind is what f says of the pin in the join key of body: "" when body is no key, as when
// f does not know it.
func (l lookups) nodeKeyKind(body string, f func(word, pin string) Kind) Kind {
	pin, decoded := l.nodeKeys[body]
	switch {
	case !decoded && len(l.nodeKeys) >= maxNodeKeys:
		return KindTooLarge
	case !decoded:
		pin = nodeKeyPin(body)
		l.nodeKeys[body] = pin
	}
	// A colon, which no word has, keeps a pin apart from a word of the same letters.
	switch {
	case pin == "":
		return ""
	case !l.take(":" + pin):
		return KindTooLarge
	}
	return f("", pin)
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

// words yields where text holds what a secret of the tables could be: whole runs of
// [A-Za-z0-9_-] outside the blobs (maxBlob), their parts, and the API keys and webhook secrets by
// their shape, which such a run may only begin with ("mk_…_old").
func words(text string, binary bool) iter.Seq[span] {
	return func(yield func(span) bool) {
		for chunk := range base64Padded.runs(text, minWord) {
			if chunk.to-chunk.from > maxBlob {
				continue
			}
			for word := range base64url.runs(text[chunk.from:chunk.to], minWord) {
				for part := range parts(text, word.past(chunk.from), binary) {
					if !yield(part) {
						return
					}
				}
			}
		}
		for _, sh := range []shape{apiKeyShape, webhookSecretShape} {
			for at := range sh.in(text, binary) {
				if !yield(at) {
					return
				}
			}
		}
	}
}

// parts yields what of a run of [A-Za-z0-9_-] could be a token: the whole of it, and each of its
// runs of letters and digits, as "_" and "-" join a token to words where nothing else may stand,
// in the payload of a bot's start link say ("sub_<token>"). In the bytes of a format (binary) a
// letter of the format's may stand right beside a token: those of the panel's are looked for at
// both ends of a longer run.
func parts(text string, word span, binary bool) iter.Seq[span] {
	return func(yield func(span) bool) {
		if word.to-word.from <= maxWord && !yield(word) {
			return
		}
		for part := range base62.runs(text[word.from:word.to], minWord) {
			part = part.past(word.from)
			n := part.to - part.from
			if n <= maxWord && part != word && !yield(part) {
				return
			}
			if binary && n > subTokenLen && (!yield(span{part.from, part.from + subTokenLen}) || !yield(span{part.to - subTokenLen, part.to})) {
				return
			}
		}
	}
}

// nodeKeyBody is the body of the join key text goes on with after a nodeKeyPrefix, "" when it is
// none: the base64 of one object of JSON. The key ends where the object does, whatever comes
// next: another key, the next line of a text, a letter of a format's.
func nodeKeyBody(text string) string {
	run := text[:nodeKeyChars.lead(text, maxNodeKeyBody)]
	if len(run) < minNodeKeyBody {
		return ""
	}
	encoded := strings.NewReplacer("\r", "", "\n", "").Replace(run)
	if len(encoded)%4 == 1 {
		encoded = encoded[:len(encoded)-1] // six bits are no byte
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var object json.RawMessage
	if err := d.Decode(&object); err != nil {
		return ""
	}
	end := 0
	for n := base64.RawURLEncoding.EncodedLen(int(d.InputOffset())); n > 0; end++ {
		if base64url[run[end]] {
			n--
		}
	}
	if end < minNodeKeyBody {
		return ""
	}
	return run[:end]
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
