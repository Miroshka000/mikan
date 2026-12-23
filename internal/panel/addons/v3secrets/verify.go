package v3secrets

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // HMAC-SHA1 is what partners sign webhooks with
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/netfetch"
)

// macHashes are the hashes of the signatures, by the names of egress.VerifyAlgs.
var macHashes = map[string]func() hash.Hash{
	"hmac-sha256": sha256.New,
	"hmac-sha1":   sha1.New,
	"hmac-sha512": sha512.New,
}

const (
	encodingHex    = "hex"
	encodingBase64 = "base64"
)

// Signature is what an addon asks to check or to sign, with the fields of the API's body.
type Signature struct {
	Alg  string
	Data []byte
	// MAC is the signature to check, written in Encoding: one of egress.MACEncodings, the first of
	// them for "".
	MAC, Encoding string
}

// Verify says whether s was made with the secret name of user, or is its value (egress.VerifyEqual).
// Past egress.VerifyFailuresMax noes in egress.VerifyFailuresWindow it says neither: a secret would be
// guessed by it. The checks of a payment's notification are bounded otherwise (ofNotification).
func (u *Uses) Verify(ctx context.Context, user User, name string, s Signature) (bool, error) {
	matches, err := s.check(user.PaymentProvider)
	if err != nil {
		return false, err
	}
	notification := u.ofNotification(user, s)
	if _, internal := paymentMACs[s.Alg]; internal && !notification {
		return false, unknownAlg()
	}
	build, err := u.declaring(ctx, user, name)
	if err != nil {
		return false, err
	}
	if s.Alg == egress.VerifyEqual && len(build.Manifest.Secrets[name].Hosts) > 0 {
		return false, netfetch.RefOnly(name)
	}
	ref, err := u.secrets.ByReference(ctx, user.IID, user.Item, []string{name}, build.Manifest.Secrets)
	if err != nil {
		return false, refusedUse(err)
	}
	valid := matches(ref.Values[0])
	if notification {
		return valid, nil
	}
	wait, tell := u.failures.count(checked{user.IID, name}, valid, u.now())
	if tell && u.blocked != nil {
		u.blocked(ctx, user.IID, name)
	}
	if wait > 0 {
		return false, &netfetch.Error{Code: addonauth.CodeRateLimited, Value: egress.VerifyLimit, Wait: wait}
	}
	return valid, nil
}

// MAC signs s.Data with the secret name of user, written in s.Encoding. A signature of anything is as
// good as the value, so it is for the secrets Read gives alone.
func (u *Uses) MAC(ctx context.Context, user User, name string, s Signature) (string, error) {
	newHash, ok := macHashes[s.Alg]
	if !ok {
		return "", unknownAlg()
	}
	encoding, err := s.encoding()
	if err != nil {
		return "", err
	}
	value, err := u.Read(ctx, user, name)
	if err != nil {
		return "", err
	}
	mac := macOf(newHash, value, s.Data)
	if encoding == encodingBase64 {
		return base64.StdEncoding.EncodeToString(mac), nil
	}
	return hex.EncodeToString(mac), nil
}

// check is the check of s against a value, which takes the same time whatever it says. payments: the
// algorithms of a payment adapter are known too.
func (s Signature) check(payments bool) (func(value string) bool, error) {
	if s.Alg == egress.VerifyEqual {
		if s.MAC != "" {
			return nil, &netfetch.FieldError{Field: "mac", Code: netfetch.FieldConflict}
		}
		return func(value string) bool {
			// The sums are of one length, so how long the value is does not show either.
			given, own := sha256.Sum256(s.Data), sha256.Sum256([]byte(value))
			return hmac.Equal(given[:], own[:])
		}, nil
	}
	mac := s.mac(payments)
	if mac == nil {
		return nil, unknownAlg()
	}
	encoding, err := s.encoding()
	if err != nil {
		return nil, err
	}
	given := decodeMAC(encoding, s.MAC)
	return func(value string) bool { return hmac.Equal(given, mac(value, s.Data)) }, nil
}

// mac is how s.Alg signs data by the value of a secret, nil for an algorithm that is not known.
func (s Signature) mac(payments bool) func(value string, data []byte) []byte {
	if newHash, ok := macHashes[s.Alg]; ok {
		return func(value string, data []byte) []byte { return macOf(newHash, value, data) }
	}
	if payments {
		return paymentMACs[s.Alg]
	}
	return nil
}

func unknownAlg() error { return &netfetch.FieldError{Field: "alg", Code: netfetch.FieldEnum} }

func (s Signature) encoding() (string, error) {
	switch {
	case s.Encoding == "":
		return egress.MACEncodings[0], nil
	case !slices.Contains(egress.MACEncodings, s.Encoding):
		return "", &netfetch.FieldError{Field: "mac_encoding", Code: netfetch.FieldEnum}
	}
	return s.Encoding, nil
}

// decodeMAC reads a signature somebody sent the addon: nil, which none is equal to, for one that is
// not written in encoding.
func decodeMAC(encoding, text string) []byte {
	var mac []byte
	var err error
	if encoding == encodingBase64 {
		text = strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(text, "="))
		mac, err = base64.RawStdEncoding.DecodeString(text)
	} else {
		mac, err = hex.DecodeString(text)
	}
	if err != nil {
		return nil
	}
	return mac
}

func macOf(newHash func() hash.Hash, key string, data []byte) []byte {
	h := hmac.New(newHash, []byte(key))
	h.Write(data)
	return h.Sum(nil)
}

// checked is a secret of an installation as its failed checks are counted.
type checked struct{ iid, name string }

// failures are the checks that failed within egress.VerifyFailuresWindow. The panel is one process, so
// its memory is the whole count.
type failures struct {
	mu  sync.Mutex
	had map[checked]*failed
}

type failed struct {
	at   []time.Time // of each failure, egress.VerifyFailuresMax at most, the oldest first
	told time.Time   // when the admin was told
}

// count takes the outcome of a check of c. wait > 0: too many have failed, the outcome does not count
// and is not to be told, and the next check is in wait; tell: the admin is to hear of it.
func (f *failures) count(c checked, valid bool, now time.Time) (wait time.Duration, tell bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	before := now.Add(-egress.VerifyFailuresWindow)
	for other, had := range f.had { // few: the secrets the addons check
		had.at = slices.DeleteFunc(had.at, func(at time.Time) bool { return !at.After(before) })
		if len(had.at) == 0 && !had.told.After(before) {
			delete(f.had, other)
		}
	}
	had := f.had[c]
	if had != nil && len(had.at) >= egress.VerifyFailuresMax {
		if tell = !had.told.After(before); tell {
			had.told = now
		}
		return had.at[0].Sub(before), tell
	}
	if valid {
		return 0, false
	}
	if had == nil {
		had = &failed{}
		if f.had == nil {
			f.had = map[checked]*failed{}
		}
		f.had[c] = had
	}
	had.at = append(had.at, now)
	return 0, false
}
