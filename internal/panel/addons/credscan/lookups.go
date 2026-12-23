package credscan

import (
	"bytes"
	"encoding/base64"
	"encoding/json"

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

// lookups are what of one value has been looked at: its distinct words and node keys' pins, as
// far as LoadSecrets reads them and Scan compares them (both count them here, in the same order,
// so that Scan stops where LoadSecrets stopped reading), and the bodies of the join keys decoded.
type lookups struct {
	keys     map[string]struct{} // words, and pins after a colon: MaxLookups of them
	nodeKeys map[string]string   // bodies of join keys, maxNodeKeys of them, and their pins
	// blobs: of a blob the words as long as a subscription's token are looked at as well. Redact
	// does, for a long list of tokens; Scan takes a blob for an image.
	blobs bool
}

func newLookups(blobs bool) lookups {
	return lookups{keys: map[string]struct{}{}, nodeKeys: map[string]string{}, blobs: blobs}
}

// hits are the words and the node keys in r that f knows, asked about every word and every node
// key's pin in turn, the one empty when the other is given. Past MaxLookups or maxNodeKeys of
// the value each is KindTooLarge.
func (l lookups) hits(r *reading, f func(word, pin string) Kind) []hit {
	var hits []hit
	look := func(at span) {
		kind, word := KindTooLarge, r.text[at.from:at.to]
		if l.take(word) {
			kind = f(word, "")
		}
		if kind != "" {
			hits = append(hits, hit{kind, at})
		}
	}
	l.eachWord(r, look)
	for _, sh := range []shape{apiKeyShape, webhookSecretShape} {
		for at := range sh.in(r.text, r.binary) {
			look(at)
		}
	}
	for prefix := range occurrences(r.text, nodeKeyPrefix) {
		body := nodeKeyBody(r.text[prefix.to:])
		if body == "" {
			continue
		}
		if kind := l.nodeKeyKind(body, f); kind != "" {
			hits = append(hits, hit{kind, span{prefix.from, prefix.to + len(body)}})
		}
	}
	return hits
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

// eachWord calls look with where r holds what a secret of the tables could be: whole runs of
// [A-Za-z0-9_-] outside the blobs (maxBlob), and their parts. A word the lines of a text are
// joined in is none: each two lines would make one.
func (l lookups) eachWord(r *reading, look func(at span)) {
	if r.joined {
		return
	}
	for chunk := range base64Padded.runs(r.text, minWord) {
		within := r.text[chunk.from:chunk.to]
		if len(within) > maxBlob {
			l.eachBlobWord(within, func(at span) { look(at.past(chunk.from)) })
			continue
		}
		for word := range base64url.runs(within, minWord) {
			eachPart(within, word, r.binary, func(at span) { look(at.past(chunk.from)) })
		}
	}
}

// eachBlobWord calls look with the runs of letters and digits in a blob that are as long as a
// subscription's token to the letter: of an image, one in some two thousand characters.
func (l lookups) eachBlobWord(blob string, look func(at span)) {
	if !l.blobs {
		return
	}
	for run := range base62.runs(blob, subTokenLen) {
		if run.to-run.from == subTokenLen {
			look(run)
		}
	}
}

// eachPart calls look with what of word, a run of [A-Za-z0-9_-] in text, could be a token: the
// whole of it, and each of its runs of letters and digits, as "_" and "-" join a token to words
// where nothing else may stand, in the payload of a bot's start link say ("sub_<token>"). In the
// bytes of a format (binary) a letter of the format's may stand right beside a token: those of
// the panel's are looked for at both ends of a longer run.
func eachPart(text string, word span, binary bool, look func(at span)) {
	if word.to-word.from <= maxWord {
		look(word)
	}
	for part := range base62.runs(text[word.from:word.to], minWord) {
		part = part.past(word.from)
		n := part.to - part.from
		if n <= maxWord && part != word {
			look(part)
		}
		if binary && n > subTokenLen {
			look(span{part.from, part.from + subTokenLen})
			look(span{part.to - subTokenLen, part.to})
		}
	}
}

// nodeKeyBody is the body of the join key text goes on with after a nodeKeyPrefix, "" when it is
// none: the base64 of one object of JSON. The key ends where the object does, whatever comes
// next: another key, the next line, a letter of a format's.
func nodeKeyBody(text string) string {
	run := text[:base64url.lead(text, maxNodeKeyBody)]
	if len(run) < minNodeKeyBody {
		return ""
	}
	if len(run)%4 == 1 {
		run = run[:len(run)-1] // six bits are no byte
	}
	raw, err := base64.RawURLEncoding.DecodeString(run)
	if err != nil {
		return ""
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var object json.RawMessage
	if err := d.Decode(&object); err != nil {
		return ""
	}
	if end := base64.RawURLEncoding.EncodedLen(int(d.InputOffset())); end >= minNodeKeyBody {
		return run[:end]
	}
	return ""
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
