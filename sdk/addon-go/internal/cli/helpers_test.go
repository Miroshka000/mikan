package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
)

// testManifest is signed by the test key B of RFC 8032, 7.1, whose seed anybody knows.
const testManifest = `{
  "manifest": 3,
  "ref": "acme/hello",
  "version": "1.0.0",
  "name": {"en": "Hello"},
  "description": {"en": "Подпись как в publish.mdx"},
  "publisher": {"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
  "engines": {"addon-api": ">=3.0 <4"},
  "runtime": {"type": "container", "image": "ghcr.io/acme/hello", "digest": "sha256:4b1d2c3e5f60718293a4b5c6d7e8f9000112233445566778899aabbccddeeff0"}
}
`

const testDigest = "4b1d2c3e5f60718293a4b5c6d7e8f9000112233445566778899aabbccddeeff0"

func rfcKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	seed, err := hex.DecodeString("4ccd089b28ff96da9db6c346ec114e0f5b8a319f35aba624da8cf6ed4fb8a6fb")
	if err != nil {
		t.Fatal(err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func fp(key ed25519.PrivateKey) string { return addontrust.Fingerprint(keystore.PublicOf(key)) }

var errStopped = errors.New("the process has ended here")

// memory is a key store that ends the run at its operation number stopAt, counted from 1.
type memory struct {
	entries     map[string]string
	ops, stopAt int
}

func (m *memory) step() error {
	m.ops++
	if m.stopAt > 0 && m.ops >= m.stopAt {
		return errStopped
	}
	return nil
}

func (m *memory) Get(account string) (string, error) {
	if err := m.step(); err != nil {
		return "", err
	}
	secret, ok := m.entries[account]
	if !ok {
		return "", keystore.ErrNotFound
	}
	return secret, nil
}

func (m *memory) Set(account, secret string) error {
	if err := m.step(); err != nil {
		return err
	}
	m.entries[account] = secret
	return nil
}

func (m *memory) Delete(account string) error {
	if err := m.step(); err != nil {
		return err
	}
	if _, ok := m.entries[account]; !ok {
		return keystore.ErrNotFound
	}
	delete(m.entries, account)
	return nil
}

// author is an author's computer: a project and a key store.
type author struct {
	t      *testing.T
	dir    string
	memory *memory
	now    time.Time
	tool   toolFunc
	// printed is all the commands have printed.
	printed strings.Builder
}

// newAuthor has testManifest and its key.
func newAuthor(t *testing.T) *author {
	t.Helper()
	t.Setenv(keystore.EnvKey, "")
	a := &author{t: t, dir: t.TempDir(), memory: &memory{entries: map[string]string{}}, now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	a.write(manifestFile, testManifest)
	if err := keystore.New(a.memory).Create("acme", rfcKey(t)); err != nil {
		t.Fatal(err)
	}
	return a
}

// run gives the exit code of a command and what it printed.
func (a *author) run(stdin string, args ...string) (code int, stdout, stderr string) {
	a.t.Helper()
	var out, errs bytes.Buffer
	app := &App{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errs, Keys: keystore.New(a.memory), Now: func() time.Time { return a.now }, Tool: a.tool, Version: "1.0.0-rc.1"}
	code = Main(context.Background(), args, app)
	a.printed.WriteString(out.String() + errs.String())
	return code, out.String(), errs.String()
}

func (a *author) mustRun(args ...string) string {
	a.t.Helper()
	code, stdout, stderr := a.run("", args...)
	if code != exitOK {
		a.t.Fatalf("%v: exit code %d: %s", args, code, stderr)
	}
	return stdout
}

// refused wants the command to fail with a reason that has want.
func (a *author) refused(want string, args ...string) {
	a.t.Helper()
	if code, _, stderr := a.run("", args...); code != exitFailed || !strings.Contains(stderr, want) {
		a.t.Errorf("%v: exit code %d, %q, want a reason with %q", args, code, stderr, want)
	}
}

func (a *author) read(name string) string {
	a.t.Helper()
	b, err := os.ReadFile(filepath.Join(a.dir, name))
	if err != nil {
		a.t.Fatal(err)
	}
	return string(b)
}

func (a *author) write(name, text string) string {
	a.t.Helper()
	path := filepath.Join(a.dir, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		a.t.Fatal(err)
	}
	return path
}

func (a *author) writeKey(name string, key ed25519.PrivateKey) string {
	a.t.Helper()
	text, err := keystore.MarshalPEM(key)
	if err != nil {
		a.t.Fatal(err)
	}
	return a.write(name, string(text))
}

// key is what the key store has under account, nil for none.
func (a *author) key(account string) ed25519.PrivateKey {
	a.t.Helper()
	key, err := keystore.New(&memory{entries: a.memory.entries}).Load(account)
	if err != nil && !errors.Is(err, keystore.ErrNotFound) {
		a.t.Fatal(err)
	}
	return key
}

// pkcs8Body is the line of base64 in the PEM of key.
func pkcs8Body(t *testing.T, key ed25519.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

// keptSecret wants none of the private keys the author has had in anything printed.
func (a *author) keptSecret(keys ...ed25519.PrivateKey) {
	a.t.Helper()
	for secret := range maps.Values(a.memory.entries) {
		if strings.Contains(a.printed.String(), secret) {
			a.t.Error("a command has printed an entry of the key store")
		}
	}
	for _, key := range keys {
		for _, form := range []string{hex.EncodeToString(key.Seed()), base64.StdEncoding.EncodeToString(key.Seed()), base64.StdEncoding.EncodeToString(key), pkcs8Body(a.t, key)} {
			if strings.Contains(a.printed.String(), form) {
				a.t.Error("a command has printed a private key")
			}
		}
	}
	if strings.Contains(a.printed.String(), "PRIVATE KEY") {
		a.t.Error("a command has printed a PEM of a private key")
	}
}
