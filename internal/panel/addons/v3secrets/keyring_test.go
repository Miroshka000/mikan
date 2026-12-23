package v3secrets

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// testKeyring is the keyring of a master key of tests, digits over and over.
func testKeyring(t *testing.T, digits string) *Keyring {
	t.Helper()
	k, err := NewKeyring(strings.Repeat(digits, 64/len(digits)))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// seal is value sealed by k for the secret name of iid.
func seal(t *testing.T, k *Keyring, iid, name, value string) v3store.SealedSecret {
	t.Helper()
	s, err := k.Seal(iid, name, value)
	if err != nil {
		t.Fatalf("seal %d bytes: %v", len(value), err)
	}
	return s
}

// A key opens what it sealed, whatever the text, the shortest and the longest value of the
// contract included. What is kept has the form the columns of addon_secrets take.
func TestKeyringOpensWhatItSealed(t *testing.T) {
	k := testKeyring(t, "0a")
	for what, value := range map[string]string{
		"a byte":             "x",
		"the longest":        strings.Repeat("y", egress.SecretValueMaxBytes),
		"other scripts":      "пароль 密码",
		"control characters": "a\r\nb\x00c",
	} {
		s := seal(t, k, "subs", "api_key", value)
		if s.Name != "api_key" || s.KeyID != k.KeyID() || len(s.Nonce) != 12 || len(s.Ciphertext) != len(value)+16 {
			t.Errorf("%s: sealed as %q by %q, nonce of %d bytes, %d bytes for %d", what, s.Name, s.KeyID, len(s.Nonce), len(s.Ciphertext), len(value))
		}
		if got, err := k.Open("subs", s); err != nil || got != value {
			t.Errorf("%s: opened %d bytes, %v", what, len(got), err)
		}
	}
}

// A nonce is a value's own: two under one key would give away both values.
func TestEachValueHasItsOwnNonce(t *testing.T) {
	k := testKeyring(t, "0a")
	nonces := map[string]bool{}
	for range 100 {
		s := seal(t, k, "subs", "api_key", "the same value")
		if nonces[string(s.Nonce)] {
			t.Fatal("a nonce came twice")
		}
		nonces[string(s.Nonce)] = true
	}
}

// A secret is bound to its installation and its name (§9.3): a row moved to another of either
// does not open, so no write to the table gives one addon the secret of another.
func TestSecretOpensOnlyWhereItWasSealed(t *testing.T) {
	k := testKeyring(t, "0a")
	s := seal(t, k, "subs", "api_key", "a value")
	for _, c := range []struct{ iid, name string }{
		{"shop", "api_key"},
		{"subs", "api_key2"},
		{"sub", "api_key"},
		{"sub", "sapi_key"},
		{"subs-api", "key"},
		{"", "subs|api_key"},
		{"subs|api_key", ""},
	} {
		moved := s
		moved.Name = c.name
		if value, err := k.Open(c.iid, moved); !errors.Is(err, ErrCorrupt) || value != "" {
			t.Errorf("as %q of %q: %q, %v", c.name, c.iid, value, err)
		}
	}
	if _, err := k.Open("subs", s); err != nil {
		t.Errorf("where it was sealed: %v", err)
	}
}

// A byte changed anywhere in what is kept, or bytes of another length, are ErrCorrupt.
func TestAChangedByteDoesNotOpen(t *testing.T) {
	k := testKeyring(t, "0a")
	s := seal(t, k, "subs", "api_key", "a value")
	flipped := func(b []byte, i int) []byte {
		b = bytes.Clone(b)
		b[i] ^= 1
		return b
	}
	refused := func(what string, s v3store.SealedSecret) {
		t.Helper()
		if value, err := k.Open("subs", s); !errors.Is(err, ErrCorrupt) || value != "" {
			t.Errorf("%s: %q, %v", what, value, err)
		}
	}
	for i := range s.Ciphertext {
		changed := s
		changed.Ciphertext = flipped(s.Ciphertext, i)
		refused(fmt.Sprintf("byte %d of the ciphertext", i), changed)
	}
	for i := range s.Nonce {
		changed := s
		changed.Nonce = flipped(s.Nonce, i)
		refused(fmt.Sprintf("byte %d of the nonce", i), changed)
	}
	for _, n := range []int{0, 11, 13, 16} {
		changed := s
		changed.Nonce = make([]byte, n)
		refused(fmt.Sprintf("a nonce of %d bytes", n), changed)
	}
	for _, n := range []int{0, 15, 16, len(s.Ciphertext) - 1} {
		changed := s
		changed.Ciphertext = s.Ciphertext[:n]
		refused(fmt.Sprintf("%d bytes of the ciphertext", n), changed)
	}
}

// A secret another key sealed is told by its key id, apart from a damaged one: the admin enters
// it anew. The id is not taken at its word: a secret given this key's id still does not open.
func TestAnotherKeysSecretDoesNotOpen(t *testing.T) {
	mine, other := testKeyring(t, "0a"), testKeyring(t, "0b")
	if mine.KeyID() == other.KeyID() {
		t.Fatalf("two keys of one id %s", mine.KeyID())
	}
	s := seal(t, other, "subs", "api_key", "a value")
	if _, err := mine.Open("subs", s); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("the other key's: %v", err)
	}
	s.KeyID = mine.KeyID()
	if _, err := mine.Open("subs", s); !errors.Is(err, ErrCorrupt) {
		t.Errorf("the other key's under this one's id: %v", err)
	}
}

// What a release before this one kept opens for good: the id of a key, the additional data and
// the layout of a ciphertext are the format of the table. The record is made outside of Go
// (Node's AES-256-GCM over "subs|partner_token").
func TestKeyringReadsTheFormatForGood(t *testing.T) {
	k := testKeyring(t, "0123456789abcdef")
	if k.KeyID() != "22ce6a479f27382a" {
		t.Errorf("key id %s", k.KeyID())
	}
	kept := v3store.SealedSecret{Name: "partner_token", KeyID: "22ce6a479f27382a", Nonce: []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}}
	var err error
	kept.Ciphertext, err = hex.DecodeString("51bb4aadd767f2b64a70189f576f1d10f81d946f592097cc390b071ded29f3c8a11aee56e179ba2a13cd731494")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := k.Open("subs", kept); err != nil || got != "пароль партнёра" {
		t.Errorf("opened %q, %v", got, err)
	}
}

// Without its master key (a nil keyring) the panel seals nothing and opens nothing: the API
// answers secrets_unavailable, and what is kept waits.
func TestWithoutAKeyNothingIsSealedOrOpened(t *testing.T) {
	var none *Keyring
	if _, err := none.Seal("subs", "api_key", "a value"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("seal: %v", err)
	}
	if _, err := none.Open("subs", seal(t, testKeyring(t, "0a"), "subs", "api_key", "a value")); !errors.Is(err, ErrUnavailable) {
		t.Errorf("open: %v", err)
	}
	if none.KeyID() != "" {
		t.Errorf("key id %q", none.KeyID())
	}
}

// A value has 1 to 8192 bytes (egress.yaml, secret_value), what the table takes; the refusal does
// not repeat it.
func TestSealTakesTheContractsLengths(t *testing.T) {
	k := testKeyring(t, "0a")
	for _, value := range []string{"", strings.Repeat("y", egress.SecretValueMaxBytes+1)} {
		_, err := k.Seal("subs", "api_key", value)
		if !errors.Is(err, ErrLength) {
			t.Errorf("%d bytes: %v", len(value), err)
			continue
		}
		if strings.Contains(err.Error(), "yy") {
			t.Errorf("the refusal repeats the value: %v", err)
		}
	}
}

// The master key is 64 hex digits, as the installer writes them. Anything else is refused, and
// the refusal has nothing of it: it goes to the log.
func TestNewKeyringTakesAMasterKeyAlone(t *testing.T) {
	for what, masterKey := range map[string]string{
		"nothing":        "",
		"a digit short":  strings.Repeat("e", 63),
		"half a key":     strings.Repeat("e", 32),
		"a digit more":   strings.Repeat("e", 65),
		"a longer key":   strings.Repeat("e", 128),
		"no digit":       strings.Repeat("e", 63) + "g",
		"a space inside": strings.Repeat("e", 32) + " " + strings.Repeat("e", 31),
		"no text":        strings.Repeat("\xee", 64),
	} {
		k, err := NewKeyring(masterKey)
		if err == nil || k != nil {
			t.Errorf("%s: taken", what)
			continue
		}
		for _, piece := range []string{"eee", "'g'", "U+", `\xee`, "' '"} {
			if strings.Contains(err.Error(), piece) {
				t.Errorf("%s: the refusal quotes the key: %v", what, err)
			}
		}
	}
}

// A keyring prints as nothing, in a format and in a line of the log.
func TestKeyringPrintsNothing(t *testing.T) {
	const digits = "0123456789abcdef"
	k := testKeyring(t, digits)
	raw, err := hex.DecodeString(digits)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		fmt.Fprintf(&out, format+"\n", k)
		fmt.Fprintf(&out, format+"\n", struct{ Keys *Keyring }{k})
	}
	slog.New(slog.NewTextHandler(&out, nil)).Info("text", "keys", k)
	slog.New(slog.NewJSONHandler(&out, nil)).Info("json", "keys", k)
	for what, piece := range map[string]string{"hex": digits, "bytes": string(raw), "a list of the bytes": strings.Trim(fmt.Sprint(raw), "[]")} {
		if strings.Contains(out.String(), piece) {
			t.Errorf("printed the key as %s:\n%s", what, out.String())
		}
	}
}
