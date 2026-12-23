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

// signedLinkIn: str holds the token of a link an old panel signed, its signature checked with
// that panel's secret, so the panel still serves the link (subsrc.Handler.Legacy).
// legacy_sub_tokens keeps only the user such a token names, never the token: the signature
// alone tells one.
func (s PanelSecrets) signedLinkIn(str string) bool {
	for from, to := range SignedTokens(str) {
		if s.signedByOldPanel(str[from:to]) {
			return true
		}
	}
	return false
}

// SignedTokens yields where str may hold the token of a link Marzban or PasarGuard signed, as
// the bounds of a slice of it. That is by form alone: the signature tells one
// (panelimport.Verifier). These are the words (Marzban's own format), two runs joined by a dot
// whose second is an HMAC's (PasarGuard's), and three a JWT's header begins.
func SignedTokens(str string) iter.Seq2[int, int] {
	return func(yield func(from, to int) bool) {
		for end := 0; end < len(str); {
			from := end + wordsStart(str[end:])
			end = from + dottedRun(str[from:])
			parts := strings.Split(str[from:end], ".")
			for i, part := range parts {
				to := from + len(part)
				if len(part) >= minWord && !yield(from, to) {
					return
				}
				if i+1 < len(parts) && len(parts[i+1]) == hmacChars && !yield(from, to+1+hmacChars) {
					return
				}
				if i+2 < len(parts) && strings.HasPrefix(part, jwtHeader) && !yield(from, to+1+len(parts[i+1])+1+len(parts[i+2])) {
					return
				}
				from = to + 1
			}
		}
	}
}

// wordsStart is where the first run of words and dots of str begins, its length without one.
func wordsStart(str string) int {
	if i := strings.IndexFunc(str, func(r rune) bool { return !notDottedWord(r) }); i >= 0 {
		return i
	}
	return len(str)
}

// dottedRun is the length of the run of words and dots str begins with.
func dottedRun(str string) int {
	if i := strings.IndexFunc(str, notDottedWord); i >= 0 {
		return i
	}
	return len(str)
}

// signedByOldPanel: the old panel's secret checks token's signature.
func (s PanelSecrets) signedByOldPanel(token string) bool {
	_, _, ok := s.legacy.Who(token)
	return ok
}

// notDottedWord: r is neither a character of a word nor a dot.
func notDottedWord(r rune) bool {
	return notWord(r) && r != '.'
}
