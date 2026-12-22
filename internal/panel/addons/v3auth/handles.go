package v3auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"strconv"
	"strings"
)

// AccountPrefix starts an installation's handle of a Telegram account (§4.7).
const AccountPrefix = "acc_"

// HandleKeyBytes is the length of an installation's key of handles (addon_installs.handle_key).
const HandleKeyBytes = 32

// handleChars is how many base32 characters of the HMAC a handle keeps, 100 bits of it.
const handleChars = 20

// accountDomain keeps the HMAC of an account's id apart from that of any other number the same
// key makes a handle of.
const accountDomain = "account:"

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
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(accountDomain + strconv.FormatInt(tgID, 10)))
	return AccountPrefix + handleBase32.EncodeToString(mac.Sum(nil))[:handleChars]
}

// IsAccountHandle: s has the form of an account's handle, so nothing else is looked up.
func IsAccountHandle(s string) bool {
	h, ok := strings.CutPrefix(s, AccountPrefix)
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
