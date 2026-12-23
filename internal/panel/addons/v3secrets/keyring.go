package v3secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth/v3store"
)

const (
	// masterKeySize is the length of the master key, AES-256's.
	masterKeySize = 32
	// keyIDContext comes before the key in the hash its id is made of, so the id is good for
	// nothing else; keyIDSize is how many bytes of the hash the id has. Both are the format of
	// addon_secrets.key_id: another would make every secret kept look like another key's.
	keyIDContext = "mikan addon master key id\n"
	keyIDSize    = 8
)

var (
	// ErrUnavailable: the panel has no master key, so it neither keeps nor reads a secret
	// (secrets_unavailable for the admin).
	ErrUnavailable = errors.New("v3secrets: the panel has no master key")
	// ErrUnknownKey: another master key encrypted the secret, such as the one of the server a
	// copy of the database came from.
	ErrUnknownKey = errors.New("v3secrets: another master key encrypted the secret")
	// ErrCorrupt: this key does not open the secret, though it is named as the one that sealed
	// it: its bytes changed, or they are of another installation or name.
	ErrCorrupt = errors.New("v3secrets: the secret does not decrypt")
	// ErrLength: a value is no longer than the contract lets, and never empty.
	ErrLength = fmt.Errorf("v3secrets: a value has 1 to %d bytes", egress.SecretValueMaxBytes)
)

// errMasterKey says no more of a master key it refuses: encoding/hex quotes the digit it stops
// at, and the error goes to the log.
var errMasterKey = fmt.Errorf("v3secrets: a master key is %d hex digits", hex.EncodedLen(masterKeySize))

// Keyring encrypts the secrets of the addons under the panel's master key and opens them (§9.3):
// AES-256-GCM, a random nonce for each value, and the installation and the name of the secret as
// additional data. A nil Keyring is a panel without its key: it answers ErrUnavailable. A Keyring
// prints as nothing.
type Keyring struct {
	aead cipher.AEAD
	id   string
}

// NewKeyring is the keyring of a master key, 64 hex digits, as the installer makes it.
func NewKeyring(masterKey string) (*Keyring, error) {
	key, err := hex.DecodeString(masterKey)
	if err != nil || len(key) != masterKeySize {
		return nil, errMasterKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("v3secrets: AES: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("v3secrets: GCM: %w", err)
	}
	sum := sha256.Sum256(append([]byte(keyIDContext), key...))
	return &Keyring{aead: aead, id: hex.EncodeToString(sum[:keyIDSize])}, nil
}

// KeyID names the master key in the rows it encrypts, "" without one. It tells two keys apart
// and nothing of either.
func (k *Keyring) KeyID() string {
	if k == nil {
		return ""
	}
	return k.id
}

// Seal encrypts value as the secret name of the installation iid.
func (k *Keyring) Seal(iid, name, value string) (v3store.SealedSecret, error) {
	if k == nil {
		return v3store.SealedSecret{}, ErrUnavailable
	}
	if value == "" || len(value) > egress.SecretValueMaxBytes {
		return v3store.SealedSecret{}, ErrLength
	}
	nonce := make([]byte, k.aead.NonceSize())
	rand.Read(nonce) // never fails: crypto/rand stops the process rather than give less
	return v3store.SealedSecret{
		Name: name, KeyID: k.id, Nonce: nonce,
		Ciphertext: k.aead.Seal(nil, nonce, []byte(value), boundTo(iid, name)),
	}, nil
}

// Open is the value of a secret of the installation iid. An error tells why there is none to
// use: ErrUnavailable, ErrUnknownKey or ErrCorrupt.
func (k *Keyring) Open(iid string, s v3store.SealedSecret) (string, error) {
	switch {
	case k == nil:
		return "", ErrUnavailable
	case s.KeyID != k.id:
		return "", ErrUnknownKey
	case len(s.Nonce) != k.aead.NonceSize(): // Open of GCM panics on one
		return "", ErrCorrupt
	}
	value, err := k.aead.Open(nil, s.Nonce, s.Ciphertext, boundTo(iid, s.Name))
	if err != nil {
		return "", ErrCorrupt // GCM says no more than that itself
	}
	return string(value), nil
}

// boundTo is the additional data of a secret: whose it is and its name. Neither an iid nor a name
// has the separator in it, so no two secrets share it.
func boundTo(iid, name string) []byte { return []byte(iid + "|" + name) }

// String keeps the key out of print and log lines.
func (*Keyring) String() string { return "" }

// GoString keeps it out of %#v.
func (*Keyring) GoString() string { return "" }
