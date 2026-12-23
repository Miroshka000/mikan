package credscan

import (
	"iter"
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

// hit is a credential found in a text: what it is and where.
type hit struct {
	kind Kind
	span
}

// asKind adds each part of found to hits as a credential of kind.
func asKind(hits []hit, kind Kind, found iter.Seq[span]) []hit {
	for at := range found {
		hits = append(hits, hit{kind, at})
	}
	return hits
}

// shape is a credential a value may not hold whoever it belongs to (§10.5): a prefix and as many
// characters of body as length says.
type shape struct {
	kind   Kind
	prefix string
	body   *chars
	length int
}

var (
	apiKeyShape        = shape{KindAPIKey, apiKeyPrefix, base62, apiKeyLen}
	webhookSecretShape = shape{KindWebhookSecret, webhookSecretPrefix, base62, webhookSecretLen}
)

// holderMarker is the secret part of the holder's bot token (<n>:mbt_…): pasted without the
// bot's number it is handed out all the same.
var holderMarker = strings.TrimPrefix(v3auth.BotTokenMarker, ":")

// shapes are found anywhere in a string: one pasted into a sentence or an address is handed out
// as much as one pasted alone.
var shapes = []shape{
	apiKeyShape,
	{KindSupportToken, support.TokenPrefix, base62, support.TokenLen},
	webhookSecretShape,
	{KindAddonToken, v3auth.BootstrapPrefix, base64url, v3auth.TokenChars},
	{KindAddonToken, v3auth.AccessPrefix, base64url, v3auth.TokenChars},
	{KindAddonToken, holderMarker, base64url, v3auth.TokenChars},
}

// in yields where text holds the shape, with no letter or digit right before it and no character
// of its body right after it: a longer word that only holds one is none. In the bytes of a
// format (binary) a letter beside it may be the format's, and says nothing.
func (sh shape) in(text string, binary bool) iter.Seq[span] {
	return func(yield func(span) bool) {
		for prefix := range occurrences(text, sh.prefix) {
			n := sh.body.lead(text[prefix.to:], sh.length+1)
			alone := n == sh.length && (prefix.from == 0 || !base62[text[prefix.from-1]])
			if (alone || binary && n >= sh.length) && !yield(span{prefix.from, prefix.to + sh.length}) {
				return
			}
		}
	}
}

// A Telegram bot's token: the bot's id, a colon and 30 to 40 characters (§10.5), 35 of them as
// Telegram mints it.
const (
	minBotID        = 5
	maxBotID        = 12
	minBotSecret    = 30
	maxBotSecret    = 40
	mintedBotSecret = 35
)

// botTokens yields where text holds a Telegram bot's token. The id is a whole run of digits
// after no token character, so the letters of a Bot API address ("bot123:…") leave the panel's
// own token to be found by its value. In the bytes of a format (binary) what goes on past the
// token as Telegram mints it is taken for the format's, and so is a letter before the id; a number
// with a hash after its colon is no token there either.
func botTokens(text string, binary bool) iter.Seq[span] {
	return func(yield func(span) bool) {
		for colon := range occurrences(text, ":") {
			if token, ok := botTokenAt(text, colon, binary); ok && !yield(token) {
				return
			}
		}
	}
}

// botTokenAt is the token of a Telegram bot around colon.
func botTokenAt(text string, colon span, binary bool) (token span, ok bool) {
	id := 0
	for id <= maxBotID && id < colon.from && digits[text[colon.from-id-1]] {
		id++
	}
	secret := base64url.lead(text[colon.to:], maxBotSecret+1)
	if id < minBotID || secret < minBotSecret {
		return span{}, false
	}
	if binary {
		id, secret = min(id, maxBotID), min(secret, mintedBotSecret)
		return span{colon.from - id, colon.to + secret}, hexDigits.lead(text[colon.to:], secret) < secret
	}
	before := colon.from - id
	alone := id <= maxBotID && secret <= maxBotSecret && (before == 0 || !base64url[text[before-1]])
	return span{before, colon.to + secret}, alone
}

// shapesIn are the credentials text holds by their shape, one shape's after another's.
func shapesIn(text string, binary bool) []hit {
	var hits []hit
	for _, sh := range shapes {
		hits = asKind(hits, sh.kind, sh.in(text, binary))
	}
	return asKind(hits, KindBotToken, botTokens(text, binary))
}

// occurrences yields where text holds part, one after another; an empty part is nowhere.
func occurrences(text, part string) iter.Seq[span] {
	return func(yield func(span) bool) {
		for from := 0; part != ""; {
			i := strings.Index(text[from:], part)
			if i < 0 {
				return
			}
			at := from + i
			from = at + len(part)
			if !yield(span{at, from}) {
				return
			}
		}
	}
}
