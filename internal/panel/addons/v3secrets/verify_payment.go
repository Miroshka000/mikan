package v3secrets

import (
	"crypto/md5" //nolint:gosec // a provider of payments signs its notifications with MD5
	"crypto/sha256"
	"slices"

	"mikan/internal/egress"
)

// What a payment adapter checks beside what every addon does (spec §16.3): the notifications of its
// provider. They come to it as items of the inbox, and a check that names the one in hand is bounded by
// the item and not by the failures of the hour: anybody may send the panel a forged notification, and
// ten of them would else hold up the real ones for an hour. The contract is points.yaml,
// payment.provider: verify; no reference for authors has it.

const (
	paymentNotification = "payment.webhook" // the kind of the item in inbox.yaml
	// paymentChecksMax is how many checks one notification gets (per_item_max).
	paymentChecksMax = 8
)

// paymentMACs are the signatures of the providers that sign in a way of their own: of data by the
// value of a secret. They are for a notification in hand alone.
var paymentMACs = map[string]func(value string, data []byte) []byte{
	"hmac-sha256-sha256key": func(value string, data []byte) []byte {
		key := sha256.Sum256([]byte(value))
		return macOf(sha256.New, string(key[:]), data)
	},
	"md5-colon-secret": func(value string, data []byte) []byte {
		sum := md5.Sum(slices.Concat(data, []byte(":"+value))) //nolint:gosec // see the import
		return sum[:]
	},
}

// Items are the items of the inbox the addons have in hand (inbox.Dispatcher).
type Items interface {
	// UseItem says whether iid has the item itemID of kind in hand and has used it less than limit
	// times, and counts the use.
	UseItem(iid, itemID, kind string, limit int) bool
}

// ofNotification: the check s of user is one of the notification it names, and is counted as such.
// Every other goes by the rules of any addon. So does egress.VerifyEqual with an item: it compares
// the value itself, and no provider's signature needs it.
func (u *Uses) ofNotification(user User, s Signature) bool {
	return user.PaymentProvider && user.Item != "" && s.Alg != egress.VerifyEqual &&
		u.items.UseItem(user.IID, user.Item, paymentNotification, paymentChecksMax)
}
