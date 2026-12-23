package credscan

import (
	"strings"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/support"
)

// The formats of the credentials whose owners keep them unexported: api/apikeys.go mints mk_
// and 40 base62, webhooks/sign.go whsec_ and 40 base62. TestMintedAPIKeyHasCredscansShape and
// TestScanKnowsAMintedWebhookSecret keep this copy in step.
const (
	apiKeyPrefix        = "mk_"
	apiKeyLen           = 40
	webhookSecretPrefix = "whsec_"
	webhookSecretLen    = 40
)

// A Telegram bot's token is the bot's id, a colon and a secret (§10.5).
const (
	botIDMin, botIDMax         = 5, 12
	botSecretMin, botSecretMax = 30, 40
)

// class tells the characters a part of a token is made of; all of them are ASCII.
type class func(c byte) bool

func digit(c byte) bool     { return '0' <= c && c <= '9' }
func base62(c byte) bool    { return digit(c) || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
func base64url(c byte) bool { return base62(c) || c == '_' || c == '-' }

// shape is a credential a value may not hold whoever it belongs to (§10.5).
type shape struct {
	kind Kind
	// marker is what each of them holds: a string is looked at around its markers alone, a few dozen
	// characters at each. An addon's page chooses the string and how often it is scanned.
	marker string
	// around: a credential stands at the marker between before and after.
	around func(before, after string) bool
}

// holderMarker is the secret part of the holder's bot token (<n>:mbt_…): pasted without the
// bot's number it is handed out all the same.
var holderMarker = strings.TrimPrefix(v3auth.BotTokenMarker, ":")

// shapes are found anywhere in a string: one pasted into a sentence or an address is handed out
// as much as one pasted alone.
var shapes = []shape{
	{KindAPIKey, apiKeyPrefix, token(base62, apiKeyLen)},
	{KindSupportToken, support.TokenPrefix, token(base62, support.TokenLen)},
	{KindWebhookSecret, webhookSecretPrefix, token(base62, webhookSecretLen)},
	{KindAddonToken, v3auth.BootstrapPrefix, token(base64url, v3auth.TokenChars)},
	{KindAddonToken, v3auth.AccessPrefix, token(base64url, v3auth.TokenChars)},
	{KindAddonToken, holderMarker, token(base64url, v3auth.TokenChars)},
	{KindBotToken, ":", botTokenAround},
}

// token is a prefix and n characters of body, with no letter or digit right before it and no
// character of body right after it: a longer word that only holds one is none.
func token(body class, n int) func(before, after string) bool {
	return func(before, after string) bool {
		return runBefore(before, base62, 1) == 0 && runAfter(after, body, n+1) == n
	}
}

// botTokenAround is a Telegram bot's token around its colon. The id is a whole run of digits after no token
// character, so the letters of a Bot API address ("bot123:…") leave the panel's own token to be found
// by its value.
func botTokenAround(before, after string) bool {
	id := runBefore(before, digit, botIDMax+1)
	if id < botIDMin || id > botIDMax || runBefore(before[:len(before)-id], base64url, 1) != 0 {
		return false
	}
	secret := runAfter(after, base64url, botSecretMax+1)
	return secret >= botSecretMin && secret <= botSecretMax
}

// runAfter is how many characters of is str begins with, most at the most.
func runAfter(str string, is class, most int) int {
	n := 0
	for n < min(most, len(str)) && is(str[n]) {
		n++
	}
	return n
}

// runBefore is how many characters of is str ends with, most at the most.
func runBefore(str string, is class, most int) int {
	n := 0
	for n < min(most, len(str)) && is(str[len(str)-1-n]) {
		n++
	}
	return n
}

// in: str holds the shape.
func (sh shape) in(str string) bool {
	for from := 0; ; {
		i := strings.Index(str[from:], sh.marker)
		if i < 0 {
			return false
		}
		at := from + i
		from = at + len(sh.marker)
		if sh.around(str[:at], str[from:]) {
			return true
		}
	}
}

// shapeOf is the kind of the first shape str holds, "" for none.
func shapeOf(str string) Kind {
	for _, sh := range shapes {
		if sh.in(str) {
			return sh.kind
		}
	}
	return ""
}
