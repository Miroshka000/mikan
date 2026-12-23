package v3auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"strconv"
	"strings"
)

// AccountPrefix starts an installation's handle of a Telegram account (§4.7), and AdminPrefix that of
// who opened one of its pages in the admin panel (§8.6). DevicePrefix starts its handle of a device,
// what stands for the HWID in the answers to an addon (§9.4).
const (
	AccountPrefix = "acc_"
	AdminPrefix   = "adm_"
	DevicePrefix  = "hwid_"
)

// AccountHandleParam is the path parameter of an operation that names an account by its handle:
// {account} of /api/v1/accounts and /api/v1/balances. Elsewhere an account is its tg_id.
const AccountHandleParam = "account"

// HandleKeyBytes is the length of an installation's key of handles (addon_installs.handle_key).
const HandleKeyBytes = 32

// handleChars is how many base32 characters of the HMAC a handle keeps, 100 bits of it.
const handleChars = 20

// The domains keep the HMAC of an id apart from those of the other numbers the same key makes
// handles of: an account, an admin and a support access may have one number.
const (
	accountDomain  = "account:"
	adminDomain    = "admin:"
	operatorDomain = "support:"
	deviceDomain   = "hwid:"
)

// handleBase32 is the alphabet of a handle, A-Z and 2-7 without padding.
var handleBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewHandleKey is a random key of handles.
func NewHandleKey() []byte {
	key := make([]byte, HandleKeyBytes)
	// crypto/rand.Read does not return an error since Go 1.24: it crashes the program instead.
	_, _ = rand.Read(key)
	return key
}

// AccountHandle is the handle of the account tgID in the installation of key: acc_ and the
// start of an HMAC of its id. It stays the same for the installation, and without the key two
// installations cannot tell that their handles are of one account, nor anyone the account.
func AccountHandle(key []byte, tgID int64) string {
	return handle(key, AccountPrefix, accountDomain, strconv.FormatInt(tgID, 10))
}

// AdminHandle is the handle of the admin of id in the installation of key, as AccountHandle is of an
// account: the addon knows him again and learns nothing of who he is.
func AdminHandle(key []byte, id int64) string {
	return handle(key, AdminPrefix, adminDomain, strconv.FormatInt(id, 10))
}

// OperatorHandle is the handle of a support operator in the installation of key, by the access the
// admin gave him. It is of the form of AdminHandle and never the admin's own.
func OperatorHandle(key []byte, access int64) string {
	return handle(key, AdminPrefix, operatorDomain, strconv.FormatInt(access, 10))
}

// DeviceHandle is the handle of the device of hwid in the installation of key: the same for the
// device wherever the addon meets it, and another one in every other installation. "" stays "": the
// place the apps without an id share is no device.
func DeviceHandle(key []byte, hwid string) string {
	if hwid == "" {
		return ""
	}
	return handle(key, DevicePrefix, deviceDomain, hwid)
}

func handle(key []byte, prefix, domain, id string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(domain + id))
	return prefix + handleBase32.EncodeToString(mac.Sum(nil))[:handleChars]
}

// interactionDomain keeps the HMAC of an interaction apart from those of the handles.
const interactionDomain = "interaction:"

// InteractionToken is the itx_ an installation of key gets with what came from source under id, an
// update or an event, of the account tgID (§4.7). What is given again carries the same one, so an
// idempotency key made of it stays the same too. Bots number their updates apart: with the account
// in it, an update of another bot of the same number is another interaction.
func InteractionToken(key []byte, source InteractionSource, id string, tgID int64) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(interactionDomain + string(source) + ":" + strconv.FormatInt(tgID, 10) + ":" + id))
	return InteractionPrefix + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// IsAccountHandle: s has the form of an account's handle, so nothing else is looked up.
func IsAccountHandle(s string) bool { return isHandle(s, AccountPrefix) }

func isHandle(s, prefix string) bool {
	h, ok := strings.CutPrefix(s, prefix)
	if !ok || len(h) != handleChars {
		return false
	}
	for _, r := range h {
		if (r < 'A' || r > 'Z') && (r < '2' || r > '7') {
			return false
		}
	}
	return true
}
