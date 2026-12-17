package credscan

import (
	"crypto/sha256"
	"encoding/base64"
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
// alone tells one. Tried are the words (Marzban's own format), two runs joined by a dot whose
// second is an HMAC's (PasarGuard's), and three a JWT's header begins.
func (s PanelSecrets) signedLinkIn(str string) bool {
	for run := range strings.FieldsFuncSeq(str, notDottedWord) {
		parts := strings.Split(run, ".")
		for i, part := range parts {
			if len(part) >= minWord && s.signedByOldPanel(part) {
				return true
			}
			if i+1 < len(parts) && len(parts[i+1]) == hmacChars && s.signedByOldPanel(part+"."+parts[i+1]) {
				return true
			}
			if i+2 < len(parts) && strings.HasPrefix(part, jwtHeader) && s.signedByOldPanel(strings.Join(parts[i:i+3], ".")) {
				return true
			}
		}
	}
	return false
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
