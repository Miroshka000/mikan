package values

import (
	"strings"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// Refusal is a message that is not sent for what is in it. Nothing in it is a value or tells
// whose a subscription is: it goes to the addon as it stands.
type Refusal struct {
	Code addonauth.Code
	// Placeholder is the one refused, as the addon wrote it, cut to maxQuoted characters; "" with
	// a code that is about none.
	Placeholder string
	Why         string
}

func (r *Refusal) Error() string {
	out := string(r.Code)
	if r.Placeholder != "" {
		out += ": " + r.Placeholder
	}
	return out + ": " + r.Why
}

// The reasons. One is for every subscription there is no link of for the one who gets the
// message: another's, one that does not exist and one of an account that has none.
const (
	whyUnknown  = "the panel has no such placeholder"
	whyField    = "it is not allowed in this field"
	whyApart    = "it must stand apart: between spaces, on a line of its own or alone in a code"
	whyGlued    = "what is right behind the code it is alone in would go on with its address: put a space there"
	whyAddress  = "it must stand in the text, not in an address"
	whyWhole    = "it must be the whole value of the field"
	whyChat     = "it works only in the private chat of its subscriber"
	whyOwner    = "the account that gets the message has no such subscription with a link"
	whyApp      = "there is no such app, or the panel hides it; the apps are: "
	whyMiniApp  = "the Mini App is off or the panel has no trusted certificate for it; GET /api/v1/bot/config tells whether it opens"
	whyTooLong  = "with the placeholders filled in the text is longer than Telegram takes"
	whyRunsInto = "a link runs into the value of the placeholder"
)

// maxQuoted bounds what a refusal quotes: an unclosed placeholder goes on to the end of the text.
const maxQuoted = 64

func denied(placeholder, why string) error {
	if utf8.RuneCountInString(placeholder) > maxQuoted {
		placeholder = string([]rune(placeholder)[:maxQuoted]) + "…"
	}
	return &Refusal{Code: addonauth.CodePlaceholderDenied, Placeholder: placeholder, Why: why}
}

func noSuchApp(p Placeholder, apps []string) error {
	return denied(p.String(), whyApp+strings.Join(apps, ", "))
}
