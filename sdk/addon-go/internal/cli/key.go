package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
)

var keyCommands = []command{
	{"new", "<ns>", "make a key for the namespace and store it", runKeyNew},
	{"import", "<ns> <file.pem | ->", "store the key of a PEM file or of stdin", runKeyImport},
	{"show", "[--key-file FILE] <ns>", "print publisher.key and the fingerprint, never the private key", runKeyShow},
	{"export", "[--fingerprint SHA256:...] <ns>", "print the PRIVATE key as PEM, for a copy or for " + keystore.EnvKey + " of CI", runKeyExport},
}

func runKey(ctx context.Context, a *App, args []string) error {
	return dispatch(ctx, a, "mikan-addon key", keyCommands, args)
}

// nsPattern is publisher.ns of the manifest's schema.
var nsPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}$`)

func checkNS(ns string) error {
	if !nsPattern.MatchString(ns) || ns == localNS {
		return &usageError{fmt.Sprintf("%q is no namespace of a publisher: it is the owner of the repository on GitHub in lower case", ns)}
	}
	return nil
}

// parseNS is parse of a command whose first argument is a namespace.
func parseNS(a *App, name string, args []string, more ...string) ([]string, error) {
	rest, err := parse(a.newFlags(name), args, append([]string{"<ns>"}, more...)...)
	if err != nil {
		return nil, err
	}
	return rest, checkNS(rest[0])
}

func runKeyNew(_ context.Context, a *App, args []string) error {
	rest, err := parseNS(a, "key new", args)
	if err != nil {
		return err
	}
	ns := rest[0]
	switch _, err := a.Keys.Load(ns); {
	case err == nil:
		return fmt.Errorf("the key of %s: %w; mikan-addon rotate changes a key", ns, keystore.ErrExists)
	case !errors.Is(err, keystore.ErrNotFound):
		return withKeyHint(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := a.Keys.Create(ns, key); err != nil {
		return withKeyHint(err)
	}
	if err := a.sayKey(key); err != nil {
		return err
	}
	a.say("A lost key cannot be replaced: keep a copy outside of this computer (mikan-addon key export %s).", ns)
	return nil
}

func runKeyImport(_ context.Context, a *App, args []string) error {
	rest, err := parseNS(a, "key import", args, "<file.pem | ->")
	if err != nil {
		return err
	}
	var key ed25519.PrivateKey
	if rest[1] == "-" {
		key, err = keystore.ReadPEM(a.Stdin)
	} else {
		key, err = keystore.ReadFile(rest[1])
	}
	if err != nil {
		return err
	}
	if err := a.Keys.Create(rest[0], key); err != nil {
		return withKeyHint(err)
	}
	return a.sayKey(key)
}

func runKeyShow(_ context.Context, a *App, args []string) error {
	flags := a.newFlags("key show")
	keyFile := flags.String("key-file", "", "a PEM file with the key, instead of the key store")
	rest, err := parse(flags, args, "<ns>")
	if err != nil {
		return err
	}
	if err := checkNS(rest[0]); err != nil {
		return err
	}
	key, from, err := a.publisherKey(rest[0], *keyFile)
	if err != nil {
		return err
	}
	if err := a.sayKey(key); err != nil {
		return err
	}
	a.say("from: %s", from)
	return nil
}

// runKeyExport prints the private key: it is the one command that does.
func runKeyExport(_ context.Context, a *App, args []string) error {
	flags := a.newFlags("key export")
	fingerprint := flags.String("fingerprint", "", "a former key of the namespace, which a rotation has replaced")
	rest, err := parse(flags, args, "<ns>")
	if err != nil {
		return err
	}
	account := rest[0]
	if err := checkNS(account); err != nil {
		return err
	}
	if *fingerprint != "" {
		account = keystore.FormerAccount(account, *fingerprint)
	}
	key, err := a.Keys.Load(account)
	if err != nil {
		return withKeyHint(err)
	}
	text, err := keystore.MarshalPEM(key)
	if err != nil {
		return err
	}
	_, err = a.Stdout.Write(text)
	return err
}

// publisherKey is the key that signs for ns and where it is from: a file, the environment or the
// key store.
func (a *App) publisherKey(ns, file string) (key ed25519.PrivateKey, from string, err error) {
	if file != "" {
		key, err = keystore.ReadFile(file)
		return key, file, err
	}
	from = "the key store"
	if keystore.FromEnv() {
		from = keystore.EnvKey
	}
	key, err = a.Keys.Open(ns)
	return key, from, withKeyHint(err)
}

// withKeyHint adds to an error of the key store what to do about it.
func withKeyHint(err error) error {
	switch {
	case errors.Is(err, keystore.ErrUnavailable):
		return fmt.Errorf("%w; without one keep the key in a PEM file outside of the repository and pass --key-file, or set %s in CI", err, keystore.EnvKey)
	case errors.Is(err, keystore.ErrNotFound):
		return fmt.Errorf("%w; mikan-addon key new makes a key and key import takes the one you have", err)
	}
	return err
}

// sayKey prints what of a key is public.
func (a *App) sayKey(key ed25519.PrivateKey) error {
	pub := keystore.PublicOf(key)
	text, err := publicText(pub)
	if err != nil {
		return err
	}
	a.say("publisher.key: %s\nfingerprint: %s", text, addontrust.Fingerprint(pub))
	return nil
}

// publicText is pub as publisher.key has it, which ParsePublisherKey takes.
func publicText(pub ed25519.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	text := "ed25519:" + base64.StdEncoding.EncodeToString(der)
	if _, err := addontrust.ParsePublisherKey(text); err != nil {
		return "", err
	}
	return text, nil
}
