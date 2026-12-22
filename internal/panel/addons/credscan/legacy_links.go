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
// alone tells one. Tried are the words (Marzban's own format), two runs joined by a dot whose
// second is an HMAC's (PasarGuard's), and three a JWT's header begins.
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
	switch {
	case len(parts[0]) >= minWord && s.signedByOldPanel(parts[0]):
		return 1
	case len(parts) > 1 && len(parts[1]) == hmacChars && s.signedByOldPanel(strings.Join(parts[:2], ".")):
		return 2
	case len(parts) > 2 && strings.HasPrefix(parts[0], jwtHeader) && s.signedByOldPanel(strings.Join(parts[:3], ".")):
		return 3
	}
	return 0
}

// signedByOldPanel: the old panel's secret checks token's signature.
func (s PanelSecrets) signedByOldPanel(token string) bool {
	_, _, ok := s.legacy.Who(token)
	return ok
}
