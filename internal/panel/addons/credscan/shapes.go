package credscan

import (
	"regexp"
	"strconv"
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

// The characters of the tokens' bodies, as classes of a regular expression.
const (
	base62    = "0-9A-Za-z"
	base64url = "0-9A-Za-z_-"
)

// shape is a credential a value may not hold whoever it belongs to (§10.5).
type shape struct {
	kind Kind
	// marker is what a string holds for the pattern to be worth trying.
	marker string
	re     *regexp.Regexp
}

// holderMarker is the secret part of the holder's bot token (<n>:mbt_…): pasted without the
// bot's number it is handed out all the same.
var holderMarker = strings.TrimPrefix(v3auth.BotTokenMarker, ":")

// shapes are found anywhere in a string: one pasted into a sentence or an address is handed out
// as much as one pasted alone.
var shapes = []shape{
	{KindAPIKey, apiKeyPrefix, token(apiKeyPrefix, base62, apiKeyLen)},
	{KindSupportToken, support.TokenPrefix, token(support.TokenPrefix, base62, support.TokenLen)},
	{KindWebhookSecret, webhookSecretPrefix, token(webhookSecretPrefix, base62, webhookSecretLen)},
	{KindAddonToken, v3auth.BootstrapPrefix, token(v3auth.BootstrapPrefix, base64url, v3auth.TokenChars)},
	{KindAddonToken, v3auth.AccessPrefix, token(v3auth.AccessPrefix, base64url, v3auth.TokenChars)},
	{KindAddonToken, holderMarker, token(holderMarker, base64url, v3auth.TokenChars)},
	// A Telegram bot's token: the bot's id, a colon and 30 to 40 characters (§10.5). The id is
	// a whole run of digits after no token character, so the letters of a Bot API address
	// ("bot123:…") leave the panel's own token to be found by its value.
	{KindBotToken, ":", regexp.MustCompile(`(?:^|[^` + base64url + `])[0-9]{5,12}:[` + base64url + `]{30,40}(?:[^` + base64url + `]|$)`)},
}

// token is the pattern of prefix and n characters of class, with no letter or digit right
// before it and no character of class right after it: a longer word that only holds one is
// none.
func token(prefix, class string, n int) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^` + base62 + `])` + regexp.QuoteMeta(prefix) +
		`[` + class + `]{` + strconv.Itoa(n) + `}(?:[^` + class + `]|$)`)
}

// shapeOf is the kind of the first shape str holds, "" for none.
func shapeOf(str string) Kind {
	for _, sh := range shapes {
		if strings.Contains(str, sh.marker) && sh.re.MatchString(str) {
			return sh.kind
		}
	}
	return ""
}
