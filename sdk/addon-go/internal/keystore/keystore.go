// Package keystore holds the private keys of publishers for the CLI mikan-addon: in the store of
// the operating system (the keychain of macOS, Secret Service on Linux, Credential Manager on
// Windows), or, for CI, in the environment (EnvKey). It never writes a key to a file, and no key
// reaches the arguments of a process, its environment or an error.
package keystore

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// service is the name the store's entries stand under, each by its account: the namespace.
const service = "mikan-addon"

var (
	// ErrNotFound says that the store works and has no such key.
	ErrNotFound = errors.New("no such key in the key store")
	// ErrUnavailable says that this computer has no key store, or it does not answer.
	ErrUnavailable = errors.New("the key store of this computer is not available")
	// ErrExists says that another key stands under the name already.
	ErrExists = errors.New("the key store has another key under this name")
)

// Backend keeps short texts by account. Get and Delete give ErrNotFound for an account there is
// none of.
type Backend interface {
	Get(account string) (string, error)
	Set(account, secret string) error
	Delete(account string) error
}

// Store is the keys of publishers in a backend.
type Store struct{ backend Backend }

// New is the store over backend.
func New(backend Backend) *Store { return &Store{backend: backend} }

// System is the store of the operating system.
func System() *Store { return New(systemBackend{}) }

// Open is the key that signs for the namespace ns: of EnvKey when it is set, else of the store of
// the operating system.
func Open(ns string) (ed25519.PrivateKey, error) { return System().Open(ns) }

// Open is Open with the store s.
func (s *Store) Open(ns string) (ed25519.PrivateKey, error) {
	if key, set, err := fromEnv(); set {
		return key, err
	}
	return s.Load(ns)
}

// NextAccount is the account of the key a rotation of ns leads to, until the rotation is over.
func NextAccount(ns string) string { return ns + "#next" }

// FormerAccount is the account of a former key of ns by its fingerprint.
func FormerAccount(ns, fingerprint string) string { return ns + "#" + fingerprint }

// Load reads the key of an account: a namespace, its NextAccount or a FormerAccount.
func (s *Store) Load(account string) (ed25519.PrivateKey, error) {
	secret, err := s.backend.Get(account)
	if err != nil {
		return nil, fmt.Errorf("the key of %s: %w", account, err)
	}
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(secret))
	if err != nil {
		// The error of base64 tells of the bytes it stopped at.
		return nil, fmt.Errorf("the key of %s: the entry of the key store is damaged", account)
	}
	key, err := parsePKCS8(der)
	if err != nil {
		return nil, fmt.Errorf("the key of %s: %w", account, err)
	}
	return key, nil
}

// Create stores key under account and refuses with ErrExists to take the place of another one.
func (s *Store) Create(account string, key ed25519.PrivateKey) error {
	switch there, err := s.Load(account); {
	case err == nil && there.Equal(key):
		return nil
	case err == nil:
		return fmt.Errorf("the key of %s: %w", account, ErrExists)
	case !errors.Is(err, ErrNotFound):
		return err
	}
	return s.set(account, key)
}

// Replace makes key the one of ns. The key it takes the place of stays under its FormerAccount.
func (s *Store) Replace(ns string, key ed25519.PrivateKey) error {
	former, err := s.Load(ns)
	switch {
	case errors.Is(err, ErrNotFound):
		return s.set(ns, key)
	case err != nil:
		return err
	case former.Equal(key):
		return nil
	}
	if err := s.Create(FormerAccount(ns, addontrust.Fingerprint(PublicOf(former))), former); err != nil {
		return err
	}
	return s.set(ns, key)
}

// Delete drops the key of an account; one that is not there is no error.
func (s *Store) Delete(account string) error {
	if err := s.backend.Delete(account); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("the key of %s: %w", account, err)
	}
	return nil
}

// set writes key and reads it back: security -i tells of no failure by its exit code, and a key
// that was not stored is lost with the process.
func (s *Store) set(account string, key ed25519.PrivateKey) error {
	der, err := marshalPKCS8(key)
	if err != nil {
		return err
	}
	if err := s.backend.Set(account, base64.StdEncoding.EncodeToString(der)); err != nil {
		return fmt.Errorf("the key of %s: %w", account, err)
	}
	there, err := s.Load(account)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil || !there.Equal(key) {
		return fmt.Errorf("the key of %s has not been stored: %w", account, ErrUnavailable)
	}
	return nil
}

// PublicOf is the public half of key.
func PublicOf(key ed25519.PrivateKey) ed25519.PublicKey {
	return key.Public().(ed25519.PublicKey)
}
