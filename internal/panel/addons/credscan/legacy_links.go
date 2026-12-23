package credscan

import (
	"crypto/sha256"
	"encoding/base64"
	"iter"
	"strings"
)

// hmacChars is the length of PasarGuard's signature after the dot of its tokens
// (panelimport.Verifier): an HMAC-SHA256 in base64url.
var hmacChars = base64.RawURLEncoding.EncodedLen(sha256.Size)

// jwtHeader begins the header of a JWT, a JSON object in base64url: `{"` and a letter.
const jwtHeader = "eyJ"

// dottedWord are the characters of a word and the dot between the parts of a signed token.
var dottedWord = charsOf("0-9A-Za-z_.-")

// signedLinks yields where text holds the token of a link an old panel signed, its signature
// checked with that panel's secret, so the panel still serves the link (subsrc.Handler.Legacy).
// legacy_sub_tokens keeps only the user such a token names, never the token: the signature
// alone tells one, of what has the form of a token (tokenParts).
func (s PanelSecrets) signedLinks(text string) iter.Seq[span] {
	return func(yield func(span) bool) {
		if s.legacy.Secret == "" {
			return
		}
		for run := range dottedWord.runs(text, minWord) {
			parts := strings.Split(text[run.from:run.to], ".")
			for from := run.from; len(parts) > 0; {
				n := s.signedParts(parts)
				token := strings.Join(parts[:max(n, 1)], ".")
				if n > 0 && !yield(span{from, from + len(token)}) {
					return
				}
				from += len(token) + len(".")
				parts = parts[max(n, 1):]
			}
		}
	}
}

// signedParts is how many of the parts of a run make a token the old panel signed, from the
// first of them on: 0 when none do.
func (s PanelSecrets) signedParts(parts []string) int {
	for n := range tokenParts(parts) {
		if s.signedByOldPanel(strings.Join(parts[:n], ".")) {
			return n
		}
	}
	return 0
}

// tokenParts yields how many of the parts of a run, from the first of them on, have the form of
// a token an old panel signs: a word (Marzban's own format), two parts whose second is an HMAC's
// (PasarGuard's), and three a JWT's header begins.
func tokenParts(parts []string) iter.Seq[int] {
	return func(yield func(int) bool) {
		if len(parts[0]) >= minWord && !yield(1) {
			return
		}
		if len(parts) > 1 && len(parts[1]) == hmacChars && !yield(2) {
			return
		}
		if len(parts) > 2 && strings.HasPrefix(parts[0], jwtHeader) {
			yield(3)
		}
	}
}

// SignedTokens yields where text may hold the token of a link Marzban or PasarGuard signed, as
// the bounds of a slice of it. That is by form alone (tokenParts): the signature tells one
// (panelimport.Verifier).
func SignedTokens(text string) iter.Seq2[int, int] {
	return func(yield func(from, to int) bool) {
		for run := range dottedWord.runs(text, minWord) {
			parts := strings.Split(text[run.from:run.to], ".")
			for i, from := 0, run.from; i < len(parts); i++ {
				for n := range tokenParts(parts[i:]) {
					if !yield(from, from+len(strings.Join(parts[i:i+n], "."))) {
						return
					}
				}
				from += len(parts[i]) + len(".")
			}
		}
	}
}

// signedByOldPanel: the old panel's secret checks token's signature.
func (s PanelSecrets) signedByOldPanel(token string) bool {
	_, _, ok := s.legacy.Who(token)
	return ok
}
