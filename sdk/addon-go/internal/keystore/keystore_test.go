package keystore

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// memory is a backend of the tests; lossy drops what it is given, as security -i may.
type memory struct {
	entries map[string]string
	lossy   bool
}

func (m memory) Get(account string) (string, error) {
	secret, ok := m.entries[account]
	if !ok {
		return "", ErrNotFound
	}
	return secret, nil
}

func (m memory) Set(account, secret string) error {
	if !m.lossy {
		m.entries[account] = secret
	}
	return nil
}

func (m memory) Delete(account string) error {
	if _, ok := m.entries[account]; !ok {
		return ErrNotFound
	}
	delete(m.entries, account)
	return nil
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func pemOf(t *testing.T, key ed25519.PrivateKey) string {
	t.Helper()
	text, err := MarshalPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func wantKey(t *testing.T, s *Store, account string, want ed25519.PrivateKey) {
	t.Helper()
	if got, err := s.Load(account); err != nil || !got.Equal(want) {
		t.Errorf("the key of %s is not the one stored: %v", account, err)
	}
}

func TestStoreKeepsEveryKey(t *testing.T) {
	s := New(memory{entries: map[string]string{}})
	first, second := newKey(t), newKey(t)
	if err := s.Create("acme", first); err != nil {
		t.Fatal(err)
	}
	if err := s.Create("acme", first); err != nil {
		t.Errorf("the same key again: %v", err)
	}
	if err := s.Create("acme", second); !errors.Is(err, ErrExists) {
		t.Errorf("over another key: %v", err)
	}
	for range 2 {
		if err := s.Replace("acme", second); err != nil {
			t.Fatal(err)
		}
	}
	wantKey(t, s, "acme", second)
	wantKey(t, s, FormerAccount("acme", addontrust.Fingerprint(PublicOf(first))), first)
	for range 2 {
		if err := s.Delete("acme"); err != nil {
			t.Error(err)
		}
	}
	if _, err := s.Load("acme"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a deleted key: %v", err)
	}
	if err := New(memory{lossy: true}).Create("acme", first); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a store that keeps nothing: %v", err)
	}
	if _, err := New(memory{entries: map[string]string{"acme": "c2VjcmV0"}}).Load("acme"); err == nil || strings.Contains(err.Error(), "c2VjcmV0") {
		t.Errorf("a damaged entry: %v", err)
	}
}

func TestOpenTakesTheEnvironmentFirst(t *testing.T) {
	key := newKey(t)
	t.Setenv(EnvKey, pemOf(t, key))
	if got, err := Open("acme"); err != nil || !got.Equal(key) {
		t.Errorf("Open does not give the key of %s: %v", EnvKey, err)
	}
	if slices.ContainsFunc(Environ(), func(entry string) bool { return strings.HasPrefix(entry, EnvKey) }) {
		t.Errorf("a child process gets %s", EnvKey)
	}
	t.Setenv(EnvKey, "secret nonsense")
	if _, err := Open("acme"); err == nil || !strings.Contains(err.Error(), EnvKey) || strings.Contains(err.Error(), "nonsense") {
		t.Errorf("no PEM in %s: %v", EnvKey, err)
	}
	t.Setenv(EnvKey, "")
	if FromEnv() {
		t.Errorf("an empty %s counts as a key", EnvKey)
	}
}

func TestParsePEM(t *testing.T) {
	key := newKey(t)
	if got, err := ParsePEM([]byte(pemOf(t, key))); err != nil || !got.Equal(key) {
		t.Fatalf("its own PEM: %v", err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherDER, err := x509.MarshalPKCS8PrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	block := func(kind string, headers map[string]string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Headers: headers, Bytes: b}))
	}
	body := []byte("not for the error")
	for name, c := range map[string]struct{ pem, want string }{
		"encrypted":         {block(pemEncrypted, nil, body), "under a password"},
		"encrypted, legacy": {block(pemPKCS8, map[string]string{"Proc-Type": "4,ENCRYPTED"}, body), "under a password"},
		"a public key":      {block("PUBLIC KEY", nil, body), "PKCS #8"},
		"damaged":           {block(pemPKCS8, nil, body), "damaged"},
		"rsa":               {block(pemPKCS8, nil, otherDER), "not of Ed25519"},
		"no pem":            {"", "no PEM"},
		"too long":          {strings.Repeat(" ", pemMax+1), "longer"},
	} {
		_, err := ReadPEM(strings.NewReader(c.pem))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		} else if strings.Contains(err.Error(), base64.StdEncoding.EncodeToString(body)) {
			t.Errorf("%s: the error has the PEM", name)
		}
	}
}

// powerShell is text as > of Windows PowerShell 5.1 writes it into a file, or in the other order.
func powerShell(text string, order binary.AppendByteOrder) []byte {
	b := order.AppendUint16(nil, 0xFEFF)
	for _, unit := range utf16.Encode([]rune(text)) {
		b = order.AppendUint16(b, unit)
	}
	return b
}

func TestPEMInOtherEncodings(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	text, err := MarshalPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(string(text), "\n", "\r\n")
	for name, b := range map[string][]byte{
		"UTF-16 LE":     powerShell(crlf, binary.LittleEndian),
		"UTF-16 BE":     powerShell(crlf, binary.BigEndian),
		"UTF-8 and BOM": append([]byte{0xEF, 0xBB, 0xBF}, text...),
	} {
		if got, err := ParsePEM(b); err != nil || !got.Equal(key) {
			t.Errorf("%s: %v", name, err)
		}
		if !HasPrivateKey(b) {
			t.Errorf("%s: not seen as a private key", name)
		}
	}
	for _, b := range [][]byte{{0xFF, 0xFE}, {0xFE, 0xFF, 0}, nil} {
		if _, err := ParsePEM(b); err == nil || HasPrivateKey(b) {
			t.Errorf("%x is taken for a key", b)
		}
	}
	if _, err := ReadFile("a\nb"); !errors.Is(err, ErrKeyInPlace) {
		t.Errorf("a path of two lines: %v", err)
	}
}
